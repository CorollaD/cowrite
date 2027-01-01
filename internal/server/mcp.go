package server

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/corollad/cowrite/internal/render"
	"github.com/corollad/cowrite/internal/store"
	"github.com/corollad/cowrite/internal/workspace"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const mcpInstructions = `cowrite is the user's local writing app. Posts are markdown files, mostly in Chinese.
Read a post with get_post before changing it. Prefer edit_post for small changes; update_post replaces the whole body.
The text before each change is kept in cowrite's version history. Posts cannot be deleted from here.
publish_wechat_draft contacts WeChat: call it only when the user has asked to publish that post.`

// ServeMCP lets an assistant such as Claude Code work on the posts, over
// the given transport, until ctx is cancelled or the client disconnects.
//
// It runs in its own process, beside the app if that is open: the app's
// file watcher picks up what is written here.
func (s *Server) ServeMCP(ctx context.Context, version string, t mcp.Transport) error {
	return s.mcpServer(version).Run(ctx, t)
}

type (
	mcpListIn struct {
		Tag   string `json:"tag,omitempty" jsonschema:"only posts with this tag"`
		Limit int    `json:"limit,omitempty" jsonschema:"at most this many, newest first; default 50"`
	}
	mcpListOut struct {
		Posts []postSummary `json:"posts"`
		Total int           `json:"total" jsonschema:"how many posts matched before the limit"`
	}
	mcpSearchIn struct {
		Query string `json:"query" jsonschema:"text to find in titles and bodies; matched literally, not as keywords"`
		Limit int    `json:"limit,omitempty" jsonschema:"default 30"`
	}
	mcpSearchOut struct {
		Hits []store.SearchHit `json:"hits"`
	}
	mcpIDIn struct {
		ID string `json:"id" jsonschema:"post id"`
	}
	mcpCreateIn struct {
		Title string   `json:"title" jsonschema:"post title"`
		Body  string   `json:"body" jsonschema:"markdown, without front matter"`
		Tags  []string `json:"tags,omitempty"`
	}
	mcpUpdateIn struct {
		ID       string   `json:"id" jsonschema:"post id"`
		Body     string   `json:"body" jsonschema:"the complete new markdown body, without front matter"`
		BaseHash string   `json:"baseHash" jsonschema:"hash from get_post; the update is refused if the post has changed since"`
		Title    string   `json:"title,omitempty" jsonschema:"new title; omit to keep it, or to follow the first line if it did before"`
		Tags     []string `json:"tags,omitempty" jsonschema:"replaces all tags; omit to keep them"`
	}
	mcpEditIn struct {
		ID      string `json:"id" jsonschema:"post id"`
		OldText string `json:"oldText" jsonschema:"exact text to replace; must occur exactly once in the body"`
		NewText string `json:"newText" jsonschema:"replacement; empty to delete oldText"`
	}
	mcpSaved struct {
		postSummary
		Hash string `json:"hash"`
	}
	mcpPublishIn struct {
		ID     string `json:"id" jsonschema:"post id"`
		Digest string `json:"digest,omitempty" jsonschema:"summary shown under the title, at most 120 characters"`
		Theme  string `json:"theme,omitempty" jsonschema:"layout theme; omit for the default"`
	}
	mcpPublishOut struct {
		Status string `json:"status"`
		URL    string `json:"url,omitempty"`
	}
)

func (s *Server) mcpServer(version string) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "cowrite", Title: "cowrite", Version: version},
		&mcp.ServerOptions{Instructions: mcpInstructions, Capabilities: &mcp.ServerCapabilities{}})

	no, yes := false, true
	read := &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &no}
	add := &mcp.ToolAnnotations{DestructiveHint: &no, OpenWorldHint: &no}
	change := &mcp.ToolAnnotations{DestructiveHint: &yes, OpenWorldHint: &no}

	mcp.AddTool(srv, &mcp.Tool{Name: "list_posts", Annotations: read,
		Description: "List posts, most recently updated first."}, s.mcpList)
	mcp.AddTool(srv, &mcp.Tool{Name: "search_posts", Annotations: read,
		Description: "Find posts containing some text. Snippets mark the match in [brackets]."}, s.mcpSearch)
	mcp.AddTool(srv, &mcp.Tool{Name: "get_post", Annotations: read,
		Description: "Read a post's full markdown, and the hash update_post needs."}, s.mcpGet)
	mcp.AddTool(srv, &mcp.Tool{Name: "create_post", Annotations: add,
		Description: "Create a post."}, s.mcpCreate)
	mcp.AddTool(srv, &mcp.Tool{Name: "edit_post", Annotations: change,
		Description: "Replace one passage of a post, leaving the rest as it is."}, s.mcpEdit)
	mcp.AddTool(srv, &mcp.Tool{Name: "update_post", Annotations: change,
		Description: "Replace a post's whole body, and optionally its title and tags."}, s.mcpUpdate)
	mcp.AddTool(srv, &mcp.Tool{Name: "publish_wechat_draft",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &no, OpenWorldHint: &yes},
		Description: "Upload a post to the user's WeChat Official Account as a draft. It is not sent to followers. " +
			"Each call adds another draft. Only when the user has asked for it.",
	}, s.mcpPublish)
	return srv
}

// refresh picks up files changed while this process was not looking, since
// there is no watcher here. Unchanged files are not read.
func (s *Server) refresh() error { return s.ix.Sync() }

func (s *Server) mcpList(_ context.Context, _ *mcp.CallToolRequest, in mcpListIn) (*mcp.CallToolResult, mcpListOut, error) {
	out := mcpListOut{Posts: []postSummary{}}
	if err := s.refresh(); err != nil {
		return nil, out, err
	}
	posts, err := s.db.ListPosts()
	if err != nil {
		return nil, out, err
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 50
	}
	for _, p := range posts {
		if workspace.IsOutside(p.Path) {
			continue
		}
		if in.Tag != "" && !slices.Contains(p.TagList(), in.Tag) {
			continue
		}
		out.Total++
		if len(out.Posts) < limit {
			out.Posts = append(out.Posts, summarize(p))
		}
	}
	return nil, out, nil
}

func (s *Server) mcpSearch(_ context.Context, _ *mcp.CallToolRequest, in mcpSearchIn) (*mcp.CallToolResult, mcpSearchOut, error) {
	out := mcpSearchOut{Hits: []store.SearchHit{}}
	if err := s.refresh(); err != nil {
		return nil, out, err
	}
	return s.searchIndexed(in)
}

func (s *Server) searchIndexed(in mcpSearchIn) (*mcp.CallToolResult, mcpSearchOut, error) {
	out := mcpSearchOut{Hits: []store.SearchHit{}}
	limit := in.Limit
	if limit <= 0 {
		limit = 30
	}
	// The limit is for what is left without the files opened from elsewhere.
	hits, err := s.db.Search(in.Query, math.MaxInt32)
	for _, h := range hits {
		if len(out.Hits) == limit {
			break
		}
		if p, err := s.db.GetPost(h.PostID); err == nil && !workspace.IsOutside(p.Path) {
			out.Hits = append(out.Hits, h)
		}
	}
	return nil, out, err
}

func (s *Server) mcpGet(_ context.Context, _ *mcp.CallToolRequest, in mcpIDIn) (*mcp.CallToolResult, postDetail, error) {
	p, e, err := s.loadForMCP(in.ID)
	if err != nil {
		return nil, postDetail{postSummary: postSummary{Tags: []string{}}}, err
	}
	return nil, postDetail{postSummary: summarize(*p), Body: e.Post.Body, Hash: e.Hash}, nil
}

func (s *Server) mcpCreate(_ context.Context, _ *mcp.CallToolRequest, in mcpCreateIn) (*mcp.CallToolResult, mcpSaved, error) {
	d, err := s.createPost(in.Title, in.Body, in.Tags)
	return savedResult(d, err)
}

func (s *Server) mcpEdit(_ context.Context, _ *mcp.CallToolRequest, in mcpEditIn) (*mcp.CallToolResult, mcpSaved, error) {
	_, e, err := s.loadForMCP(in.ID)
	if err != nil {
		return savedResult(nil, err)
	}
	if in.OldText == "" {
		return savedResult(nil, errors.New("oldText is empty"))
	}
	if n := strings.Count(e.Post.Body, in.OldText); n != 1 {
		return savedResult(nil, fmt.Errorf("oldText occurs %d times in the post; it must occur exactly once", n))
	}
	return savedResult(s.saveForMCP(e, strings.Replace(e.Post.Body, in.OldText, in.NewText, 1), "", nil, e.Hash))
}

func (s *Server) mcpUpdate(_ context.Context, _ *mcp.CallToolRequest, in mcpUpdateIn) (*mcp.CallToolResult, mcpSaved, error) {
	_, e, err := s.loadForMCP(in.ID)
	if err != nil {
		return savedResult(nil, err)
	}
	if in.BaseHash == "" {
		return savedResult(nil, errors.New("baseHash is required: read the post with get_post first"))
	}
	return savedResult(s.saveForMCP(e, in.Body, in.Title, in.Tags, in.BaseHash))
}

func (s *Server) mcpPublish(ctx context.Context, _ *mcp.CallToolRequest, in mcpPublishIn) (*mcp.CallToolResult, mcpPublishOut, error) {
	if _, ok := render.FindTheme(in.Theme); in.Theme != "" && !ok {
		var ids []string
		for _, t := range render.Themes() {
			ids = append(ids, t.ID)
		}
		return nil, mcpPublishOut{}, fmt.Errorf("no theme %q; available: %s", in.Theme, strings.Join(ids, ", "))
	}
	if _, _, err := s.loadForMCP(in.ID); err != nil {
		return nil, mcpPublishOut{}, err
	}
	res, _, err := s.publishWeChat(ctx, in.ID, publishRequest{Digest: in.Digest, Theme: in.Theme})
	if err != nil {
		return nil, mcpPublishOut{}, err
	}
	return nil, mcpPublishOut{Status: res.Status, URL: res.RemoteURL}, nil
}

func (s *Server) loadForMCP(id string) (*store.Post, *workspace.Entry, error) {
	p, err := s.db.GetPost(id)
	if errors.Is(err, store.ErrNotFound) {
		// Perhaps added since the last look.
		if err := s.refresh(); err != nil {
			return nil, nil, err
		}
		p, err = s.db.GetPost(id)
	}
	// Access was given to the posts, not to files opened from elsewhere.
	if err != nil || workspace.IsOutside(p.Path) {
		return nil, nil, fmt.Errorf("no post with id %q", id)
	}
	e, err := s.ws.Load(s.ws.Abs(p.Path))
	if err != nil {
		return nil, nil, err
	}
	return p, e, nil
}

// saveForMCP writes a new body over the entry, keeping a copy of the old
// one first. If that copy cannot be made, nothing is changed.
func (s *Server) saveForMCP(e *workspace.Entry, body, title string, tags []string, baseHash string) (*postDetail, error) {
	if e.Hash != baseHash {
		return nil, errChangedSince
	}
	d, err := s.writeForMCP(e, body, title, tags, baseHash)
	if err == nil {
		s.updateLinkTitles("") // no editor is open here that could still change it
	}
	return d, err
}

func (s *Server) writeForMCP(e *workspace.Entry, body, title string, tags []string, baseHash string) (*postDetail, error) {
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	post, from := e.Post, e.Post.Meta.Title
	if _, err := s.history.Snapshot(post.Meta.ID, post.Body, store.KindPreAI); err != nil {
		return nil, fmt.Errorf("could not keep a copy of the current text: %w", err)
	}
	switch {
	case title != "":
		post.Meta.Title = title
	case post.Meta.Title == workspace.DeriveTitle(post.Body):
		post.Meta.Title = workspace.DeriveTitle(body)
	}
	if tags != nil {
		post.Meta.Tags = tags
	}
	post.Body = body
	post.Meta.Updated = time.Now()

	saved, err := s.ws.Save(e.Path, post, baseHash)
	if errors.Is(err, workspace.ErrConflict) {
		return nil, errChangedSince
	}
	if err != nil {
		return nil, err
	}
	s.titleChanged(post.Meta.ID, from, post.Meta.Title)
	return s.indexed(saved)
}

var errChangedSince = errors.New("the post has changed since it was read; call get_post again and redo the change on the current text")

func savedResult(d *postDetail, err error) (*mcp.CallToolResult, mcpSaved, error) {
	if err != nil {
		return nil, mcpSaved{postSummary: postSummary{Tags: []string{}}}, err
	}
	return nil, mcpSaved{postSummary: d.postSummary, Hash: d.Hash}, nil
}
