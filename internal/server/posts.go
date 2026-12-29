package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/corollad/cowrite/internal/store"
	"github.com/corollad/cowrite/internal/workspace"
	"github.com/go-chi/chi/v5"
)

type postSummary struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	Path      string   `json:"path"`
	Outside   bool     `json:"outside,omitempty"` // opened from elsewhere; Path is absolute
	Tags      []string `json:"tags"`
	WordCount int      `json:"wordCount"`
	UpdatedAt int64    `json:"updatedAt"`
}

type postDetail struct {
	postSummary
	Body string `json:"body"`
	// Hash is the editor's concurrency token: it must be sent back on save
	// so a write based on stale content can be rejected instead of
	// silently overwriting someone else's edit.
	Hash string `json:"hash"`
}

func (s *Server) handleListPosts(w http.ResponseWriter, r *http.Request) {
	out, err := s.listItems()
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "list posts", err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGetPost(w http.ResponseWriter, r *http.Request) {
	// Before reading it: this may be one of those that link there.
	s.updateLinkTitles(chi.URLParam(r, "id"))
	p, err := s.db.GetPost(chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		s.fail(w, http.StatusNotFound, "post not found", err)
		return
	}
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "get post", err)
		return
	}

	// Read the body from disk, not the index: the file is the source of
	// truth and may have changed since it was indexed.
	e, err := s.ws.Load(s.ws.Abs(p.Path))
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "read post file", err)
		return
	}
	writeJSON(w, http.StatusOK, postDetail{
		postSummary: summarize(*p),
		Body:        e.Post.Body,
		Hash:        e.Hash,
	})
}

type createPostRequest struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	// Dir is the folder to create it in; empty files it by date.
	Dir string `json:"dir,omitempty"`
	// Template is one to start from, instead of Body.
	Template string `json:"template,omitempty"`
}

func (s *Server) handleCreatePost(w http.ResponseWriter, r *http.Request) {
	var req createPostRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.fail(w, http.StatusBadRequest, "invalid request body", err)
		return
	}

	post := &workspace.Post{Meta: workspace.Meta{Title: req.Title}, Body: req.Body}
	if req.Template != "" {
		t, err := s.fromTemplate(req.Template, time.Now())
		if err != nil {
			s.failUser(w, "读取模板失败", err)
			return
		}
		post = t
	}
	d, err := s.createIn(req.Dir, post)
	if err != nil {
		s.failUser(w, "create post", err)
		return
	}
	writeJSON(w, http.StatusCreated, d)
}

func (s *Server) createPost(title, body string, tags []string) (*postDetail, error) {
	return s.createIn("", &workspace.Post{Meta: workspace.Meta{Title: title, Tags: tags}, Body: body})
}

// createIn writes a new post into a folder, or at the top of the posts tree
// if none is given.
func (s *Server) createIn(folder string, post *workspace.Post) (*postDetail, error) {
	// Finding a free name and taking it are two steps. Without the lock, two
	// posts of the same title got the same file, and the second one's text
	// replaced the first's.
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	now := time.Now()
	post.EnsureIDs(now)
	var e *workspace.Entry
	var err error
	if folder == "" {
		e, err = s.ws.Save(s.ws.NewPostPath(post.Meta.Title), post, "")
	} else {
		var dir string
		if dir, err = s.ws.Dir(folder); err == nil {
			e, err = s.ws.CreateIn(dir, post)
		}
	}
	if err != nil {
		return nil, err
	}
	return s.indexed(e)
}

// indexed records a file that was just written and returns it as the API
// describes it.
func (s *Server) indexed(e *workspace.Entry) (*postDetail, error) {
	if err := s.ix.IndexFile(e.Path); err != nil {
		return nil, fmt.Errorf("index post: %w", err)
	}
	p, err := s.db.GetPost(e.Post.Meta.ID)
	if err != nil {
		return nil, fmt.Errorf("reload post: %w", err)
	}
	return &postDetail{postSummary: summarize(*p), Body: e.Post.Body, Hash: e.Hash}, nil
}

type updatePostRequest struct {
	Title    string   `json:"title"`
	Body     string   `json:"body"`
	Tags     []string `json:"tags"`
	BaseHash string   `json:"baseHash"`
}

type conflictResponse struct {
	Error    string `json:"error"`
	DiskBody string `json:"diskBody"`
	DiskHash string `json:"diskHash"`
}

func (s *Server) handleUpdatePost(w http.ResponseWriter, r *http.Request) {
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	p, err := s.db.GetPost(chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		s.fail(w, http.StatusNotFound, "post not found", err)
		return
	}
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "get post", err)
		return
	}

	var req updatePostRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.fail(w, http.StatusBadRequest, "invalid request body", err)
		return
	}

	path := s.ws.Abs(p.Path)
	current, err := s.ws.Load(path)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "read post file", err)
		return
	}

	post := current.Post
	post.Body = req.Body
	if req.Title != "" {
		post.Meta.Title = req.Title
	} else {
		post.Meta.Title = workspace.DeriveTitle(req.Body)
	}
	if req.Tags != nil {
		post.Meta.Tags = req.Tags
	}
	post.Meta.Updated = time.Now()

	e, err := s.ws.Save(path, post, req.BaseHash)
	var ce *workspace.ConflictError
	if errors.As(err, &ce) {
		// 409 rather than an overwrite: the editor shows both versions and
		// lets the user decide.
		writeJSON(w, http.StatusConflict, conflictResponse{
			Error:    "file changed on disk",
			DiskBody: ce.DiskBody,
			DiskHash: ce.DiskHash,
		})
		return
	}
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "save post", err)
		return
	}
	if err := s.ix.IndexFile(e.Path); err != nil {
		s.fail(w, http.StatusInternalServerError, "reindex post", err)
		return
	}
	// Autosave fires constantly, so the policy inside Snapshot decides
	// whether this save is worth keeping as a restore point.
	if _, err := s.history.Snapshot(p.ID, post.Body, store.KindAuto); err != nil {
		s.log.Warn("snapshot failed", "post", p.ID, "err", err)
	}

	s.titleChanged(p.ID, p.Title, post.Meta.Title)

	updated, err := s.db.GetPost(p.ID)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "reload post", err)
		return
	}
	writeJSON(w, http.StatusOK, postDetail{
		postSummary: summarize(*updated), Body: post.Body, Hash: e.Hash,
	})
}

// handleRenamePost gives an article another title, in its text as well.
func (s *Server) handleRenamePost(w http.ResponseWriter, r *http.Request) {
	var req struct{ Title string }
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.fail(w, http.StatusBadRequest, "invalid request body", err)
		return
	}
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	p, err := s.db.GetPost(chi.URLParam(r, "id"))
	if err != nil {
		s.failPostLookup(w, err)
		return
	}
	path := s.ws.Abs(p.Path)
	cur, err := s.ws.Load(path)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "read post file", err)
		return
	}
	if err := cur.Post.SetTitle(req.Title); err != nil {
		s.failUser(w, "重命名失败", err)
		return
	}
	cur.Post.Meta.Updated = time.Now()
	e, err := s.ws.Save(path, cur.Post, cur.Hash)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "save post", err)
		return
	}
	if err := s.ix.IndexFile(path); err != nil {
		s.fail(w, http.StatusInternalServerError, "reindex post", err)
		return
	}
	s.titleChanged(p.ID, p.Title, cur.Post.Meta.Title)
	s.publishEdited([]string{p.ID})
	writeJSON(w, http.StatusOK, map[string]string{"hash": e.Hash, "body": cur.Post.Body})
}

func (s *Server) handleDeletePost(w http.ResponseWriter, r *http.Request) {
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	p, err := s.db.GetPost(chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		s.fail(w, http.StatusNotFound, "post not found", err)
		return
	}
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "get post", err)
		return
	}
	purge := r.URL.Query().Get("purge") == "1"
	// A snapshot first: deleting is the one action here that destroys
	// writing, so the text stays recoverable from version history even
	// after the file is gone.
	path := s.ws.Abs(p.Path)
	if entry, err := s.ws.Load(path); err == nil {
		if _, err := s.history.Snapshot(p.ID, entry.Post.Body, store.KindManual); err != nil {
			s.log.Warn("snapshot before delete failed", "post", p.ID, "err", err)
		}
	}

	// ?purge=1 moves the file to the trash, with the pages under it. Without
	// it the row is hidden and the markdown is left alone.
	var trashed workspace.Trashed
	if purge {
		s.snapshotUnder(workspace.SubpagesDir(path))
		if trashed, err = s.ws.Trash(path, p.Title); err != nil && !errors.Is(err, os.ErrNotExist) {
			s.failUser(w, "删除文件失败", err)
			return
		}
	}

	remove := s.db.HidePost
	if purge {
		remove = s.db.SoftDeletePost
	}
	if err := remove(p.ID); err != nil {
		s.fail(w, http.StatusInternalServerError, "delete post", err)
		return
	}
	if workspace.IsOutside(p.Path) {
		// Opened by itself, it is forgotten; in a folder it stays hidden.
		if err := s.ix.Close(p.Path); err != nil {
			s.log.Warn("close opened file failed", "path", p.Path, "err", err)
		}
	}
	if err := s.db.RemoveFromSearch(p.ID); err != nil {
		s.log.Warn("search removal failed", "post", p.ID, "err", err)
	}
	if trashed.Pages > 0 {
		if err := s.ix.Sync(); err != nil {
			s.fail(w, http.StatusInternalServerError, "reindex posts", err)
			return
		}
	}
	out := map[string]any{"purged": purge}
	if purge && err == nil {
		out["trashed"] = trashed
	}
	writeJSON(w, http.StatusOK, out)
}

func summarize(p store.Post) postSummary {
	tags := p.TagList()
	if tags == nil {
		tags = []string{}
	}
	return postSummary{
		ID: p.ID, Title: p.Title, Path: p.Path, Outside: workspace.IsOutside(p.Path), Tags: tags,
		WordCount: p.WordCount, UpdatedAt: p.UpdatedAt,
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) fail(w http.ResponseWriter, code int, msg string, err error) {
	if code >= 500 {
		s.log.Error(msg, "err", err)
	}
	writeJSON(w, code, map[string]string{"error": msg})
}
