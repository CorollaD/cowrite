package server

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/corollad/cowrite/internal/config"
	"github.com/corollad/cowrite/internal/index"
	"github.com/corollad/cowrite/internal/secret"
	"github.com/corollad/cowrite/internal/store"
	"github.com/corollad/cowrite/internal/workspace"
)

const testHost = "127.0.0.1:8080"

type testEnv struct {
	t   *testing.T
	srv *Server
	h   http.Handler
	ws  *workspace.Workspace
	dir string
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	dir := t.TempDir()
	return newTestEnvAt(t, dir)
}

func newTestEnvAt(t *testing.T, dir string) *testEnv {
	t.Helper()
	ws, err := workspace.New(dir)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}
	db, err := store.Open(filepath.Join(dir, ".cowrite", "index.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config.Config{Host: "127.0.0.1", Port: 8080, Workspace: dir}
	srv := newServer(cfg, ws, db, index.New(ws, db, log), log,
		secret.NewFileOnly(filepath.Join(dir, ".cowrite")))
	return &testEnv{t: t, srv: srv, h: srv.Handler(), ws: ws, dir: dir}
}

// do sends a request as the app's own page would: right Host, and for
// JSON bodies the JSON content type. extra headers override.
func (e *testEnv) do(method, path string, body any, extra map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	default:
		data, err := json.Marshal(b)
		if err != nil {
			e.t.Fatalf("marshal: %v", err)
		}
		rd = bytes.NewReader(data)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Host = testHost
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range extra {
		if v == "" {
			req.Header.Del(k)
		} else if k == "Host" {
			req.Host = v
		} else {
			req.Header.Set(k, v)
		}
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return v
}

func (e *testEnv) createPost(title, body string) postDetail {
	e.t.Helper()
	rec := e.do("POST", "/api/posts", createPostRequest{Title: title, Body: body}, nil)
	if rec.Code != http.StatusCreated {
		e.t.Fatalf("create post: %d %s", rec.Code, rec.Body)
	}
	return decode[postDetail](e.t, rec)
}

// ---- guard ----------------------------------------------------------------

func TestGuardHost(t *testing.T) {
	e := newTestEnv(t)
	cases := []struct {
		host string
		want int
	}{
		{"127.0.0.1:8080", http.StatusOK},
		{"localhost:8080", http.StatusOK},
		{"[::1]:8080", http.StatusOK},
		{"192.168.1.20:8080", http.StatusOK},
		{"localhost", http.StatusOK},
		// DNS rebinding: the attacker's name re-resolved to loopback.
		{"attacker.example:8080", http.StatusForbidden},
		{"attacker.example", http.StatusForbidden},
		{"localhost.attacker.example", http.StatusForbidden},
	}
	for _, c := range cases {
		rec := e.do("GET", "/api/health", nil, map[string]string{"Host": c.host})
		if rec.Code != c.want {
			t.Errorf("Host %q: got %d, want %d", c.host, rec.Code, c.want)
		}
	}
}

func TestGuardConfiguredHost(t *testing.T) {
	e := newTestEnv(t)
	e.srv.cfg.Host = "writer.lan"
	h := e.srv.Handler()
	req := httptest.NewRequest("GET", "/api/health", nil)
	req.Host = "writer.lan:8080"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("configured host refused: %d", rec.Code)
	}
}

func TestGuardRefusesCrossOrigin(t *testing.T) {
	e := newTestEnv(t)
	body := createPostRequest{Title: "x"}
	cases := []struct {
		name    string
		headers map[string]string
		want    int
	}{
		{"same origin", map[string]string{"Origin": "http://" + testHost, "Sec-Fetch-Site": "same-origin"}, http.StatusCreated},
		{"no origin (curl)", nil, http.StatusCreated},
		{"foreign origin", map[string]string{"Origin": "http://attacker.example"}, http.StatusForbidden},
		{"null origin", map[string]string{"Origin": "null"}, http.StatusForbidden},
		{"https origin", map[string]string{"Origin": "https://" + testHost}, http.StatusForbidden},
		{"cross-site fetch", map[string]string{"Sec-Fetch-Site": "cross-site"}, http.StatusForbidden},
		{"same-site fetch", map[string]string{"Sec-Fetch-Site": "same-site"}, http.StatusForbidden},
	}
	for _, c := range cases {
		rec := e.do("POST", "/api/posts", body, c.headers)
		if rec.Code != c.want {
			t.Errorf("%s: got %d, want %d (%s)", c.name, rec.Code, c.want, rec.Body)
		}
	}
}

func TestGuardContentType(t *testing.T) {
	e := newTestEnv(t)
	// A cross-site <form enctype="text/plain"> can produce a JSON-looking
	// body; it must not be accepted as an API call.
	rec := e.do("POST", "/api/posts", `{"title":"x"}`,
		map[string]string{"Content-Type": "text/plain"})
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Errorf("text/plain: got %d", rec.Code)
	}
	rec = e.do("POST", "/api/posts", `{"title":"x"}`,
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Errorf("form: got %d", rec.Code)
	}
	rec = e.do("POST", "/api/posts", `{"title":"x"}`,
		map[string]string{"Content-Type": ""})
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Errorf("missing type: got %d", rec.Code)
	}
}

func TestGuardBodyLimit(t *testing.T) {
	e := newTestEnv(t)
	big := `{"title":"x","body":"` + strings.Repeat("a", maxJSONBytes) + `"}`
	rec := e.do("POST", "/api/posts", big, map[string]string{"Content-Type": "application/json"})
	if rec.Code != http.StatusBadRequest {
		t.Errorf("oversized body: got %d", rec.Code)
	}
}

func TestSecurityHeaders(t *testing.T) {
	e := newTestEnv(t)
	rec := e.do("GET", "/", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("index: %d", rec.Code)
	}
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "unsafe-eval") {
		t.Errorf("CSP = %q", csp)
	}
	if rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Error("missing X-Frame-Options")
	}
	// The policy only works if the page has no inline script.
	if strings.Contains(rec.Body.String(), "<script>") ||
		strings.Contains(rec.Body.String(), `<script type="module">`) {
		t.Error("index.html carries inline script, which the CSP blocks")
	}
	for _, asset := range []string{"/app.js", "/app.css", "/vendor/codemirror.js"} {
		if rec := e.do("GET", asset, nil, nil); rec.Code != http.StatusOK {
			t.Errorf("%s: %d", asset, rec.Code)
		}
	}
}

// ---- posts ----------------------------------------------------------------

func TestUpdateConflict(t *testing.T) {
	e := newTestEnv(t)
	p := e.createPost("草稿", "第一版")

	rec := e.do("PUT", "/api/posts/"+p.ID,
		updatePostRequest{Body: "第二版", BaseHash: p.Hash}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("update: %d %s", rec.Code, rec.Body)
	}
	updated := decode[postDetail](t, rec)

	// A save based on the first version must not overwrite the second.
	rec = e.do("PUT", "/api/posts/"+p.ID,
		updatePostRequest{Body: "过期的修改", BaseHash: p.Hash}, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("stale update: got %d, want 409", rec.Code)
	}
	c := decode[conflictResponse](t, rec)
	if !strings.Contains(c.DiskBody, "第二版") || c.DiskHash != updated.Hash {
		t.Errorf("conflict body = %+v", c)
	}
}

func TestDeletePost(t *testing.T) {
	e := newTestEnv(t)
	keep := e.createPost("留着文件", "正文")
	purge := e.createPost("连文件删", "正文")

	if rec := e.do("DELETE", "/api/posts/"+keep.ID, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("delete: %d", rec.Code)
	}
	if _, err := os.Stat(filepath.Join(e.dir, keep.Path)); err != nil {
		t.Errorf("file removed without purge: %v", err)
	}

	if rec := e.do("DELETE", "/api/posts/"+purge.ID+"?purge=1", nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("purge: %d", rec.Code)
	}
	if _, err := os.Stat(filepath.Join(e.dir, purge.Path)); !os.IsNotExist(err) {
		t.Errorf("file still there after purge: %v", err)
	}

	list := decode[[]postSummary](t, e.do("GET", "/api/posts", nil, nil))
	if len(list) != 0 {
		t.Errorf("deleted posts still listed: %+v", list)
	}
}

func TestPublishWeChatRejectsMalformedBody(t *testing.T) {
	e := newTestEnv(t)
	p := e.createPost("t", "b")

	rec := e.do("POST", "/api/posts/"+p.ID+"/publish/wechat", `{"digest":`,
		map[string]string{"Content-Type": "application/json"})
	if rec.Code != http.StatusBadRequest ||
		!strings.Contains(rec.Body.String(), "invalid request body") {
		t.Errorf("malformed body: %d %s", rec.Code, rec.Body)
	}

	// An empty body is allowed and gets as far as the config check.
	rec = e.do("POST", "/api/posts/"+p.ID+"/publish/wechat", nil, nil)
	if strings.Contains(rec.Body.String(), "invalid request body") {
		t.Errorf("empty body refused: %s", rec.Body)
	}
}

// ---- export ---------------------------------------------------------------

func TestExportPDFAllowsOnlyPrintScript(t *testing.T) {
	e := newTestEnv(t)
	p := e.createPost("t", "正文 <img src=x onerror=alert(1)>")
	rec := e.do("GET", "/api/posts/"+p.ID+"/export?format=pdf", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("export: %d %s", rec.Code, rec.Body)
	}
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'sha256-") || strings.Contains(csp, "script-src 'self'") {
		t.Errorf("print page CSP = %q", csp)
	}
	if !strings.Contains(rec.Body.String(), "<script>"+printScript+"</script>") {
		t.Error("print script missing or altered, so its hash no longer matches")
	}
}

// ---- sounds ---------------------------------------------------------------

func TestSoundTraversal(t *testing.T) {
	e := newTestEnv(t)
	if err := os.WriteFile(filepath.Join(e.dir, ".cowrite", "secret.mp3"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		"/api/sounds/..%2Fsecret.mp3",
		"/api/sounds/..%5Csecret.mp3",
		"/api/sounds/missing.mp3",
		"/api/sounds/notes.txt",
	} {
		if rec := e.do("GET", p, nil, nil); rec.Code != http.StatusNotFound {
			t.Errorf("%s: got %d, want 404", p, rec.Code)
		}
	}
}

func TestSoundUpload(t *testing.T) {
	e := newTestEnv(t)
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("audio", "rain.mp3")
	fw.Write([]byte("ID3 fake audio"))
	mw.Close()

	rec := e.do("POST", "/api/sounds", buf.String(),
		map[string]string{"Content-Type": mw.FormDataContentType()})
	if rec.Code >= 300 {
		t.Fatalf("upload: %d %s", rec.Code, rec.Body)
	}
	list := decode[[]map[string]string](t, e.do("GET", "/api/sounds", nil, nil))
	if len(list) != 1 || list[0]["file"] != "rain.mp3" {
		t.Errorf("sounds = %+v", list)
	}
	if rec := e.do("GET", "/api/sounds/rain.mp3", nil, nil); rec.Code != http.StatusOK {
		t.Errorf("fetch uploaded: %d", rec.Code)
	}

	// The same upload from another site is refused.
	rec = e.do("POST", "/api/sounds", buf.String(), map[string]string{
		"Content-Type": mw.FormDataContentType(),
		"Origin":       "http://attacker.example",
	})
	if rec.Code != http.StatusForbidden {
		t.Errorf("cross-origin upload: got %d", rec.Code)
	}
}

// ---- AI jobs --------------------------------------------------------------

func TestJobRegistryExpiry(t *testing.T) {
	r := newJobRegistry()
	now := time.Unix(1000, 0)
	r.now = func() time.Time { return now }

	r.add("fresh", &aiJob{})
	r.add("stale", &aiJob{})
	cancelled := false
	r.add("stale-cancel", &aiJob{cancel: func() { cancelled = true }})

	now = now.Add(jobTTL / 2)
	if _, ok := r.take("fresh"); !ok {
		t.Error("fresh job not taken")
	}

	now = now.Add(jobTTL)
	if _, ok := r.take("stale"); ok {
		t.Error("expired job was handed out")
	}
	if n := r.sweep(); n != 1 {
		t.Errorf("sweep removed %d, want 1", n)
	}
	if !cancelled {
		t.Error("swept job not cancelled")
	}
	if r.size() != 0 {
		t.Errorf("%d jobs left", r.size())
	}
}

// ---- bridge pairing -------------------------------------------------------

func TestPairingTokenSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	first := newTestEnvAt(t, dir).srv.bridge.Token()
	second := newTestEnvAt(t, dir).srv.bridge.Token()
	if first == "" || first != second {
		t.Errorf("token changed across restart: %q -> %q", first, second)
	}

	rec := newTestEnvAt(t, dir).do("GET", "/api/publish/bridge", nil, nil)
	if got := decode[map[string]any](t, rec)["token"]; got != first {
		t.Errorf("status reports token %v, want %q", got, first)
	}
}
