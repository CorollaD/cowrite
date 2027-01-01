package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/corollad/cowrite/internal/store"
	"github.com/corollad/cowrite/internal/workspace"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type mcpClient struct {
	t *testing.T
	s *mcp.ClientSession
}

func (e *testEnv) mcp() mcpClient {
	e.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ours, theirs := mcp.NewInMemoryTransports()
	done := make(chan struct{})
	go func() { defer close(done); _ = e.srv.ServeMCP(ctx, "test", ours) }()
	s, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, theirs, nil)
	if err != nil {
		e.t.Fatalf("connect: %v", err)
	}
	e.t.Cleanup(func() { s.Close(); cancel(); <-done })
	return mcpClient{e.t, s}
}

// call runs a tool, decoding its result into out, and returns the error
// text the assistant would see, or "".
func (c mcpClient) call(name string, args, out any) string {
	c.t.Helper()
	res, err := c.s.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		c.t.Fatalf("%s: %v", name, err)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	if res.IsError {
		return text
	}
	if out != nil {
		if err := json.Unmarshal([]byte(text), out); err != nil {
			c.t.Fatalf("%s: decode %q: %v", name, text, err)
		}
	}
	return ""
}

func TestMCPWritesPosts(t *testing.T) {
	e := newTestEnv(t)
	c := e.mcp()

	var made mcpSaved
	if msg := c.call("create_post", mcpCreateIn{Title: "春天", Body: "# 春天\n\n花开了。\n", Tags: []string{"随笔"}}, &made); msg != "" {
		t.Fatal(msg)
	}
	var list mcpListOut
	c.call("list_posts", mcpListIn{Tag: "随笔"}, &list)
	if list.Total != 1 || list.Posts[0].ID != made.ID {
		t.Fatalf("list = %+v", list)
	}
	var found mcpSearchOut
	c.call("search_posts", mcpSearchIn{Query: "花开"}, &found)
	if len(found.Hits) != 1 {
		t.Fatalf("search = %+v", found)
	}

	if msg := c.call("edit_post", mcpEditIn{ID: made.ID, OldText: "花开了", NewText: "花谢了"}, nil); msg != "" {
		t.Fatal(msg)
	}
	var got postDetail
	c.call("get_post", mcpIDIn{ID: made.ID}, &got)
	if got.Body != "# 春天\n\n花谢了。\n" || got.Title != "春天" || len(got.Tags) != 1 {
		t.Fatalf("after edit: %+v", got)
	}

	// The text before the edit can be brought back.
	versions, err := e.srv.db.ListVersions(made.ID)
	if err != nil || len(versions) != 1 || versions[0].Kind != store.KindPreAI {
		t.Fatalf("versions = %+v, %v", versions, err)
	}
	if old, _ := e.srv.history.Restore(&versions[0]); !strings.Contains(old, "花开了") {
		t.Errorf("snapshot = %q", old)
	}

	// The hash read before that edit no longer allows an overwrite.
	if msg := c.call("update_post", mcpUpdateIn{ID: made.ID, Body: "x", BaseHash: made.Hash}, nil); !strings.Contains(msg, "changed") {
		t.Errorf("stale update: %q", msg)
	}
	if msg := c.call("update_post", mcpUpdateIn{ID: made.ID, Body: "# 夏天\n", BaseHash: got.Hash}, &made); msg != "" || made.Title != "夏天" {
		t.Errorf("update: %q %+v", msg, made)
	}
}

func TestMCPRefusesAmbiguousAndUnknown(t *testing.T) {
	e := newTestEnv(t)
	p := e.createPost("t", "一 一")
	c := e.mcp()
	if msg := c.call("edit_post", mcpEditIn{ID: p.ID, OldText: "一", NewText: "二"}, nil); !strings.Contains(msg, "2 times") {
		t.Errorf("ambiguous edit: %q", msg)
	}
	if msg := c.call("get_post", mcpIDIn{ID: "../../etc/passwd"}, nil); !strings.Contains(msg, "no post") {
		t.Errorf("unknown id: %q", msg)
	}
	if msg := c.call("publish_wechat_draft", mcpPublishIn{ID: p.ID}, nil); !strings.Contains(msg, "尚未配置") {
		t.Errorf("publish without credentials: %q", msg)
	}
	tools, err := c.s.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools.Tools {
		if strings.Contains(tool.Name, "delete") {
			t.Errorf("deleting must not be offered: %s", tool.Name)
		}
	}
}

func TestMCPSettingsRefusedWhenExposed(t *testing.T) {
	e := newTestEnv(t)
	e.srv.cfg.Host = "0.0.0.0"
	body := map[string]string{"config": `{"mcpServers":{"x":{"command":"true"}}}`}
	if rec := e.do("PUT", "/api/mcp", body, nil); rec.Code != http.StatusForbidden {
		t.Errorf("save: %d", rec.Code)
	}
	if rec := e.do("POST", "/api/mcp/check", nil, nil); rec.Code != http.StatusForbidden {
		t.Errorf("check: %d", rec.Code)
	}
}

// Files opened from elsewhere are not for the assistant, but counted toward
// the limit and could hide every post.
func TestMCPSearchLimitIsForPosts(t *testing.T) {
	e := newTestEnv(t)
	p := e.createPost("关键词", "关键词")
	elsewhere := t.TempDir() // absolute on Windows too, which "/x" is not
	for i := range 3 {
		if err := e.srv.db.UpsertPost(&store.Post{ID: fmt.Sprint("out", i), Path: filepath.Join(elsewhere, fmt.Sprint(i, ".md")),
			Title: "关键词", Tags: "[]", UpdatedAt: time.Now().Unix() + 100}); err != nil {
			t.Fatal(err)
		}
		if err := e.srv.db.IndexForSearch(fmt.Sprint("out", i), "关键词", "关键词"); err != nil {
			t.Fatal(err)
		}
	}
	hits, err := e.srv.db.Search("关键词", 2)
	if err != nil || len(hits) != 2 || hits[0].PostID == p.ID {
		t.Fatalf("the files from elsewhere do not come first: %+v (%v)", hits, err)
	}
	_, found, err := e.srv.searchIndexed(mcpSearchIn{Query: "关键词", Limit: 2})
	if err != nil || len(found.Hits) != 1 || found.Hits[0].PostID != p.ID {
		t.Errorf("search = %+v (%v), want the post", found, err)
	}
}

func TestMCPNewTitleReachesLinks(t *testing.T) {
	e := newTestEnv(t)
	c := e.mcp()
	var to, from mcpSaved
	c.call("create_post", mcpCreateIn{Title: "旧题", Body: "# 旧题\n"}, &to)
	p, err := e.srv.db.GetPost(to.ID)
	if err != nil {
		t.Fatal(err)
	}
	c.call("create_post", mcpCreateIn{Title: "另一篇", Body: "# 另一篇\n\n见[旧题](" + workspace.LinkDest(filepath.Base(p.Path)) + ")\n"}, &from)
	if msg := c.call("update_post", mcpUpdateIn{ID: to.ID, Body: "# 新题\n", BaseHash: to.Hash}, nil); msg != "" {
		t.Fatal(msg)
	}
	var got postDetail
	c.call("get_post", mcpIDIn{ID: from.ID}, &got)
	if !strings.Contains(got.Body, "[新题](") {
		t.Errorf("the link still reads %q", got.Body)
	}
}
