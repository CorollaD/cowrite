package server

import (
	"bytes"
	"encoding/json"
	"fmt"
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
	"github.com/corollad/cowrite/internal/publish/bridge"
	"github.com/corollad/cowrite/internal/render"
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
		secret.NewFileOnly(filepath.Join(dir, ".cowrite")), filepath.Join(dir, ".cowrite", "mcp.json"))
	srv.bridge = bridge.NewWithToken(pairingToken(srv.secrets, log))
	t.Cleanup(srv.tools.Close)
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

// ---- versions, images, shutdown -------------------------------------------

// A version id belongs to one post; using it under another must not hand
// out, or restore, someone else's text.
func TestVersionMustBelongToPost(t *testing.T) {
	e := newTestEnv(t)
	a, b := e.createPost("甲", "甲的正文"), e.createPost("乙", "乙的正文")
	v := decode[store.Version](t, e.do("POST", "/api/posts/"+a.ID+"/versions", nil, nil))

	path := fmt.Sprintf("/api/posts/%s/versions/%d", b.ID, v.ID)
	if rec := e.do("GET", path, nil, nil); rec.Code != http.StatusNotFound {
		t.Errorf("get: %d", rec.Code)
	}
	if rec := e.do("POST", path+"/restore", nil, nil); rec.Code != http.StatusNotFound {
		t.Errorf("restore: %d", rec.Code)
	}
	if got := decode[postDetail](t, e.do("GET", "/api/posts/"+b.ID, nil, nil)); got.Body != "乙的正文" {
		t.Errorf("post b now reads %q", got.Body)
	}
}

// Markdown rendering percent-encodes image paths, so a Chinese filename
// has to be decoded before it is looked up on disk.
func TestCollectLocalImagesDecodesNames(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"配图.png", "100%.png"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	res, err := render.New().Render("![](配图.png) ![](100%25.png) ![](..%2Fsecret.png)", render.ProfileWeChat, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := collectLocalImages(res.HTML, dir); len(got) != 2 {
		t.Errorf("found %d images, want 2 in %s", len(got), res.HTML)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(dir), "secret.png"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := readLocalImage("..%2Fsecret.png", dir); ok {
		t.Error("an encoded path escaped the post's directory")
	}
}

// An open browser tab holds an event stream that never ends by itself;
// closing the bus is what lets the server stop at once.
func TestClosingEventBusEndsStreams(t *testing.T) {
	e := newTestEnv(t)
	done := make(chan struct{})
	go func() { e.do("GET", "/api/events", nil, nil); close(done) }()
	time.Sleep(50 * time.Millisecond)
	e.srv.events.close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("event stream outlived the bus")
	}
}

// Copied HTML leaves this machine, so images beside the post go with it.
func TestRenderEmbedsLocalImages(t *testing.T) {
	e := newTestEnv(t)
	p := e.createPost("t", "x")
	dir := filepath.Dir(filepath.Join(e.dir, p.Path))
	for _, name := range []string{"配图.png", "notes.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("img"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rec := e.do("POST", "/api/render", renderRequest{
		Body:    "![](配图.png) ![](没有.png) ![](notes.txt) ![](https://a.com/b.png)",
		Profile: "wechat", EmbedFor: p.ID,
	}, nil)
	got := decode[struct {
		HTML          string
		MissingImages []string
	}](t, rec)
	if !strings.Contains(got.HTML, `src="data:image/png;base64,aW1n"`) {
		t.Errorf("local image not embedded: %s", got.HTML)
	}
	if !strings.Contains(got.HTML, `src="https://a.com/b.png"`) {
		t.Errorf("remote image altered: %s", got.HTML)
	}
	if fmt.Sprint(got.MissingImages) != "[没有.png notes.txt]" {
		t.Errorf("missing = %v", got.MissingImages)
	}
}

func imageForm(t *testing.T, data []byte) (body, contentType string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("image", "image.png")
	if err != nil {
		t.Fatal(err)
	}
	fw.Write(data)
	mw.Close()
	return buf.String(), mw.FormDataContentType()
}

// A pasted image is stored beside the post, shown through the server, and
// carried along when the post is exported.
func TestPasteImage(t *testing.T) {
	e := newTestEnv(t)
	p := e.createPost("t", "x")
	png := []byte("\x89PNG\r\n\x1a\nrest")

	body, ct := imageForm(t, png)
	rec := e.do("POST", "/api/posts/"+p.ID+"/images", body, map[string]string{"Content-Type": ct})
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload: %d %s", rec.Code, rec.Body)
	}
	path := decode[map[string]string](t, rec)["path"]
	dir := filepath.Dir(filepath.Join(e.dir, p.Path))
	if got, err := os.ReadFile(filepath.Join(dir, path)); err != nil || !bytes.Equal(got, png) {
		t.Fatalf("stored image: %q, %v", got, err)
	}

	md := "![](" + path + ") ![](https://a.com/b.png)"
	html := decode[struct{ HTML string }](t, e.do("POST", "/api/render",
		renderRequest{Body: md, Profile: "rich", LinkFor: p.ID}, nil)).HTML
	url := "/api/posts/" + p.ID + "/files/" + path
	if !strings.Contains(html, `src="`+url+`"`) || !strings.Contains(html, `src="https://a.com/b.png"`) {
		t.Errorf("linked html = %s", html)
	}
	rec = e.do("GET", url, nil, nil)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" ||
		!bytes.Equal(rec.Body.Bytes(), png) {
		t.Errorf("fetch: %d %v", rec.Code, rec.Header())
	}

	q := e.createPost("q", md)
	for _, format := range []string{"html", "pdf"} {
		rec = e.do("GET", "/api/posts/"+q.ID+"/export?format="+format, nil, nil)
		if !strings.Contains(rec.Body.String(), `src="data:image/png;base64,`) {
			t.Errorf("%s export does not carry the image", format)
		}
	}
}

func TestPasteImageRefusals(t *testing.T) {
	e := newTestEnv(t)
	p := e.createPost("t", "x")
	body, ct := imageForm(t, []byte("<svg onload=alert(1)></svg>"))
	h := map[string]string{"Content-Type": ct}
	if rec := e.do("POST", "/api/posts/"+p.ID+"/images", body, h); rec.Code != http.StatusBadRequest {
		t.Errorf("non-image: got %d", rec.Code)
	}
	if rec := e.do("POST", "/api/posts/nope/images", body, h); rec.Code != http.StatusNotFound {
		t.Errorf("unknown post: got %d", rec.Code)
	}
	if err := os.WriteFile(filepath.Join(e.dir, "posts", "secret.png"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{filepath.Base(p.Path), "..%2F..%2Fsecret.png", "../../secret.png"} {
		if rec := e.do("GET", "/api/posts/"+p.ID+"/files/"+name, nil, nil); rec.Code == http.StatusOK {
			t.Errorf("served %s", name)
		}
	}
}

// Posts of one title made at the same moment used to be given one file.
func TestCreateSameTitleAtOnce(t *testing.T) {
	e := newTestEnv(t)
	const n = 12
	type made struct {
		body, path string
		err        error
	}
	out := make(chan made, n)
	for i := range n {
		go func() {
			d, err := e.srv.createPost("同名", fmt.Sprint("正文 ", i), nil)
			if err != nil {
				out <- made{err: err}
				return
			}
			out <- made{body: fmt.Sprint("正文 ", i), path: d.Path}
		}()
	}
	seen := map[string]bool{}
	for range n {
		m := <-out
		if m.err != nil {
			t.Fatalf("create: %v", m.err)
		}
		if seen[m.path] {
			t.Errorf("%s was given out twice", m.path)
		}
		seen[m.path] = true
		data, err := os.ReadFile(e.ws.Abs(m.path))
		if err != nil || !strings.Contains(string(data), m.body) {
			t.Errorf("%s does not hold %q (%v)", m.path, m.body, err)
		}
	}
}
