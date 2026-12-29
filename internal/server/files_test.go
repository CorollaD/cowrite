package server

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func (e *testEnv) open(path string) *httptest.ResponseRecorder {
	return e.do("POST", "/api/opened", openedRequest{path}, map[string]string{desktopHeader: "k"})
}

func (e *testEnv) list() []postSummary {
	return decode[[]postSummary](e.t, e.do("GET", "/api/posts", nil, nil))
}

func TestOpenNeedsTheDesktopKey(t *testing.T) {
	e := newTestEnv(t)
	file := filepath.Join(t.TempDir(), "a.md")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Without a key set, nobody may, not even with an empty one.
	for _, key := range []string{"", "k"} {
		if rec := e.do("POST", "/api/opened", openedRequest{file}, map[string]string{desktopHeader: key}); rec.Code != http.StatusForbidden {
			t.Errorf("no key set, sent %q: %d", key, rec.Code)
		}
	}
	e.srv.cfg.DesktopKey = "k"
	if rec := e.do("POST", "/api/opened", openedRequest{file}, map[string]string{desktopHeader: "other"}); rec.Code != http.StatusForbidden {
		t.Errorf("wrong key: %d", rec.Code)
	}
	if rec := e.open(file); rec.Code != http.StatusOK {
		t.Errorf("right key: %d %s", rec.Code, rec.Body)
	}
}

func TestEditOpenedFileInPlace(t *testing.T) {
	e := newTestEnv(t)
	e.srv.cfg.DesktopKey = "k"
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	file := filepath.Join(dir, "a.md")
	before := "---\nlayout: post\n---\n\n旧"
	if err := os.WriteFile(file, []byte(before), 0o644); err != nil {
		t.Fatal(err)
	}
	id := decode[struct{ PostID string }](t, e.open(file)).PostID
	if got, _ := os.ReadFile(file); string(got) != before {
		t.Fatalf("opening changed the file: %q", got)
	}
	p := decode[postDetail](t, e.do("GET", "/api/posts/"+id, nil, nil))
	if p.Body != "旧" || !p.Outside || p.Path != file {
		t.Errorf("post = %+v", p)
	}
	if rec := e.do("PUT", "/api/posts/"+id, updatePostRequest{Body: "新 needle", BaseHash: p.Hash}, nil); rec.Code != http.StatusOK {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	if got, _ := os.ReadFile(file); string(got) != "---\nlayout: post\n---\n\n新 needle" {
		t.Errorf("saved %q", got)
	}

	// Assistants connected over MCP were given the posts, not this.
	c := e.mcp()
	var listed mcpListOut
	c.call("list_posts", map[string]any{}, &listed)
	var found mcpSearchOut
	c.call("search_posts", map[string]any{"query": "needle"}, &found)
	if listed.Total != 0 || len(found.Hits) != 0 {
		t.Errorf("mcp sees it: %+v %+v", listed, found)
	}
	if msg := c.call("get_post", map[string]any{"id": id}, nil); msg == "" {
		t.Error("mcp read it")
	}

	if rec := e.do("DELETE", "/api/posts/"+id+"?purge=1", nil, nil); rec.Code != http.StatusBadRequest {
		t.Errorf("purge: %d", rec.Code)
	}
	if rec := e.do("DELETE", "/api/posts/"+id, nil, nil); rec.Code != http.StatusOK || len(e.list()) != 0 || len(e.ws.Opened()) != 0 {
		t.Errorf("take off the list: %d, %v", rec.Code, e.ws.Opened())
	}
	if _, err := os.Stat(file); err != nil {
		t.Error(err)
	}
	if again := decode[struct{ PostID string }](t, e.open(file)).PostID; again != id || len(e.list()) != 1 {
		t.Errorf("reopened as %s", again)
	}
}

func TestOpenAndCloseFolder(t *testing.T) {
	e := newTestEnv(t)
	e.srv.cfg.DesktopKey = "k"
	e.createPost("自己的", "x")
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	for _, n := range []string{"a.md", "b.md"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(n), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e.open(dir)
	if n := len(e.list()); n != 3 {
		t.Fatalf("%d posts", n)
	}
	if err := e.srv.ix.Sync(); err != nil || len(e.list()) != 3 {
		t.Errorf("after a rescan: %d, %v", len(e.list()), err)
	}
	for _, p := range e.list() {
		if p.Path == filepath.Join(dir, "a.md") {
			e.do("DELETE", "/api/posts/"+p.ID, nil, nil)
		}
	}
	if n := len(e.list()); n != 2 {
		t.Errorf("after hiding one: %d", n)
	}
	e.open(dir)
	if n := len(e.list()); n != 3 {
		t.Errorf("opening again should bring it back: %d", n)
	}
	if rec := e.do("DELETE", "/api/opened", openedRequest{dir}, nil); rec.Code != http.StatusNoContent || len(e.list()) != 1 {
		t.Errorf("close: %d, %d posts", rec.Code, len(e.list()))
	}
}

func TestImportEndpoint(t *testing.T) {
	e := newTestEnv(t)
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	plan, _ := json.Marshal(map[string]any{"name": "n", "files": []map[string]any{
		{"path": "sub/a.md", "modified": 1577836800000}, {"path": "sub/p.png"}, {"path": "../x.md"},
	}})
	_ = mw.WriteField("plan", string(plan))
	for _, c := range []string{"# 甲\n![](p.png)", "png", "x"} {
		w, _ := mw.CreateFormFile("file", "file")
		_, _ = w.Write([]byte(c))
	}
	mw.Close()
	req := httptest.NewRequest("POST", "http://"+testHost+importPath, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	out := decode[struct {
		Posts         []postSummary
		Images        int
		Skipped       []any
		MissingImages int
	}](t, rec)
	if rec.Code != http.StatusCreated || len(out.Posts) != 1 || out.Images != 1 || len(out.Skipped) != 1 || out.MissingImages != 0 {
		t.Fatalf("%d %+v", rec.Code, out)
	}
	if p := out.Posts[0]; p.Title != "甲" || p.UpdatedAt != 1577836800 {
		t.Errorf("post = %+v", p)
	}
	if rec := e.do("GET", "/api/posts/"+out.Posts[0].ID+"/files/p.png", nil, nil); rec.Code != http.StatusOK {
		t.Errorf("image: %d", rec.Code)
	}
}
