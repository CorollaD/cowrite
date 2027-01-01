package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/corollad/cowrite/internal/store"
)

func TestArrangeImages(t *testing.T) {
	e := newTestEnv(t)
	var asked []string
	blind, answer := false, `{"places":[{"image":1,"after":2,"sure":true,"why":"讲到了它"}]}`
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		asked = append(asked, string(b))
		if blind && strings.Contains(string(b), "image_url") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		text, _ := json.Marshal(answer)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, `data: {"choices":[{"delta":{"content":`+string(text)+"}}]}\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(model.Close)
	if rec := e.do("PUT", "/api/ai/config", map[string]string{"providerId": "mine", "baseURL": model.URL, "model": "m"}, nil); rec.Code != 200 {
		t.Fatal(rec.Body)
	}

	p := e.createPost("图文", "正文")
	dir := filepath.Dir(e.srv.ws.Abs(p.Path))
	var pic bytes.Buffer
	if err := png.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 1500, 3000))); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"配图 1.png": pic.Bytes(), "b.svg": []byte("<svg/>")} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	secret := filepath.Join(filepath.Dir(e.srv.ws.PostsDir()), "secret.png")
	if err := os.WriteFile(secret, pic.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	type m = map[string]any
	run := func(look bool) (int, string) {
		t.Helper()
		asked = nil
		rec := e.do("POST", "/api/ai/arrange", m{"postId": p.ID, "article": "[1] 一\n[2] 二", "blocks": 2, "look": look, "images": []m{
			{"src": "%E9%85%8D%E5%9B%BE%201.png", "now": 1}, {"src": "b.svg"}, {"src": "https://example.com/c.png"},
			{"src": strings.Repeat("../", strings.Count(filepath.ToSlash(p.Path), "/")) + "secret.png"},
		}}, nil)
		return rec.Code, strings.TrimSpace(rec.Body.String())
	}

	if code, got := run(true); code != 200 || got != `{"places":[{"image":1,"after":2,"sure":true,"why":"讲到了它"}],"seen":[1]}` {
		t.Errorf("%d %s", code, got)
	}
	sent := regexp.MustCompile(`data:image/jpeg;base64,([^"]+)`).FindAllStringSubmatch(asked[0], -1)
	if len(sent) != 1 {
		t.Fatalf("%d images sent, want only the article's own", len(sent))
	}
	data, _ := base64.StdEncoding.DecodeString(sent[0][1])
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(data)); err != nil || cfg.Width != 512 || cfg.Height != 1024 {
		t.Errorf("sent as %+v, %v", cfg, err)
	}

	// Not allowed to look, no image leaves.
	if code, got := run(false); code != 200 || !strings.Contains(got, `"seen":[]`) || strings.Contains(asked[0], "image_url") {
		t.Errorf("%d %s", code, got)
	}
	// A model that takes no images goes by the words.
	blind = true
	if code, got := run(true); code != 200 || !strings.Contains(got, `"seen":[]`) || !strings.Contains(asked[len(asked)-1], "你看不到图片内容") {
		t.Errorf("%d %s", code, got)
	}
	answer = "我觉得都挺好"
	if code, got := run(false); code != http.StatusBadGateway || !strings.Contains(got, "没有按要求回答") {
		t.Errorf("%d %s", code, got)
	}
}

func TestSnapshotBeforeAI(t *testing.T) {
	e := newTestEnv(t)
	for query, want := range map[string]string{"?before=ai": store.KindPreAI, "": store.KindManual} {
		p := e.createPost("快照"+want, "正文"+want)
		if rec := e.do("POST", "/api/posts/"+p.ID+"/versions"+query, nil, nil); rec.Code != http.StatusCreated {
			t.Fatal(rec.Code, rec.Body)
		}
		list, err := e.srv.db.ListVersions(p.ID)
		if err != nil || len(list) != 1 || list[0].Kind != want {
			t.Errorf("%q: %+v %v, want %s", query, list, err, want)
		}
	}
}
