package server

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fakeWeChat stands in for WeChat, keeping the covers and drafts it gets.
type fakeWeChat struct {
	covers [][]byte
	drafts []map[string]any
}

func (e *testEnv) wechat() *fakeWeChat {
	e.t.Helper()
	f := &fakeWeChat{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		out := map[string]any{"access_token": "t", "expires_in": 7200, "url": "https://mmbiz/1", "media_id": "m"}
		switch {
		case strings.HasSuffix(r.URL.Path, "/add_material"):
			file, _, err := r.FormFile("media")
			if err != nil {
				e.t.Error(err)
				return
			}
			data, _ := io.ReadAll(file)
			f.covers = append(f.covers, data)
		case strings.HasSuffix(r.URL.Path, "/draft/add"):
			var body struct{ Articles []map[string]any }
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.drafts = append(f.drafts, body.Articles...)
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	e.t.Cleanup(srv.Close)
	e.t.Setenv("COWRITE_WECHAT_API", srv.URL)
	e.must(200, "PUT", "/api/publish/config", savePublishConfigRequest{AppID: "a", AppSecret: "b"})
	return f
}

func picture(t *testing.T, size int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, size, size))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// addCover does what the app does: upload the image, then save its path.
func (e *testEnv) addCover(id string, data []byte) string {
	e.t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("use", "cover")
	part, _ := mw.CreateFormFile("image", "c.png")
	_, _ = part.Write(data)
	mw.Close()
	rec := e.do("POST", "/api/posts/"+id+"/images", body.String(), map[string]string{"Content-Type": mw.FormDataContentType()})
	if rec.Code != http.StatusCreated {
		e.t.Fatalf("upload: %d %s", rec.Code, rec.Body)
	}
	path := decode[map[string]string](e.t, rec)["path"]
	e.saveMeta(200, id, func(m *postMeta) { m.Cover = path })
	return path
}

func (e *testEnv) saveMeta(code int, id string, change func(*postMeta)) {
	e.t.Helper()
	m := decode[postMeta](e.t, e.do("GET", "/api/posts/"+id+"/meta", nil, nil))
	change(&m)
	hash := decode[postDetail](e.t, e.do("GET", "/api/posts/"+id, nil, nil)).Hash
	e.must(code, "PUT", "/api/posts/"+id+"/meta", map[string]any{
		"tags": m.Tags, "cover": m.Cover, "summary": m.Summary, "baseHash": hash,
	})
}

func (e *testEnv) publishInfo(id string) publishInfo {
	e.t.Helper()
	return decode[publishInfo](e.t, e.do("GET", "/api/posts/"+id+"/publish", nil, nil))
}

// A file opened from outside can be given a cover and goes out with it,
// while nothing in its folder changes.
func TestPublishFileFromOutside(t *testing.T) {
	e := newTestEnv(t)
	e.srv.cfg.DesktopKey = "k"
	wechat := e.wechat()
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	file := filepath.Join(dir, "a.md")
	const before = "---\nlayout: post\nsummary: 原摘要\n---\n\n# 外面的文章\n\n字"
	if err := os.WriteFile(file, []byte(before), 0o644); err != nil {
		t.Fatal(err)
	}
	id := decode[struct{ PostID string }](t, e.open(file)).PostID

	if rec := e.do("POST", "/api/posts/"+id+"/publish/wechat", nil, nil); !strings.Contains(rec.Body.String(), "必须有封面") {
		t.Errorf("without a cover: %d %s", rec.Code, rec.Body)
	}
	cover := picture(t, 30)
	path := e.addCover(id, cover)
	if rec := e.do("GET", "/api/posts/"+id+"/files/"+strings.ReplaceAll(path, ":", "%3A"), nil, nil); !bytes.Equal(rec.Body.Bytes(), cover) {
		t.Errorf("the cover is not shown: %d", rec.Code)
	}
	if got := e.publishInfo(id); got.Cover != path || got.CoverMissing || got.Summary != "原摘要" || got.Title != "外面的文章" {
		t.Errorf("info = %+v", got)
	}
	e.saveMeta(200, id, func(m *postMeta) { m.Summary = "新摘要" })
	e.must(200, "POST", "/api/posts/"+id+"/publish/wechat", nil)
	if len(wechat.drafts) != 1 || wechat.drafts[0]["digest"] != "新摘要" || !bytes.Equal(wechat.covers[0], cover) {
		t.Errorf("drafts = %v", wechat.drafts)
	}

	if got, _ := os.ReadFile(file); string(got) != before {
		t.Errorf("the file changed: %q", got)
	}
	if files, _ := os.ReadDir(dir); len(files) != 1 {
		t.Errorf("files were added beside it: %v", files)
	}
	e.saveMeta(403, id, func(m *postMeta) { m.Tags = []string{"x"} })
	e.saveMeta(200, id, func(m *postMeta) { m.Cover, m.Summary = "", "原摘要" })
	if all, _ := e.srv.outsideMetas(); len(all) != 0 {
		t.Errorf("kept more than what differs: %v", all)
	}
}

func TestPublishInfo(t *testing.T) {
	e := newTestEnv(t)
	wechat := e.wechat()
	e.write("posts/a.md", "---\ncover: gone.png\n---\n\n# 一\n\n![](https://x/y.png) ![](no.png) ![](images/%E5%9B%BE.png) ![](no.png)\n")
	e.write("posts/images/图.png", string(picture(t, 10)))
	e.sync()
	id := e.items()["一"].ID
	got := e.publishInfo(id)
	if !got.CoverMissing || got.TitleLength != 1 || got.FirstImage != "images/%E5%9B%BE.png" || !slices.Equal(got.MissingImages, []string{"no.png"}) {
		t.Errorf("info = %+v", got)
	}
	// A cover that is set but gone is said to be, rather than not set.
	if rec := e.do("POST", "/api/posts/"+id+"/publish/wechat", nil, nil); rec.Code != 400 || !strings.Contains(rec.Body.String(), "找不到") {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	if path := e.addCover(id, picture(t, 20)); !strings.HasPrefix(path, "images/") {
		t.Errorf("cover of an article in the workspace is at %q", path)
	}
	e.must(200, "POST", "/api/posts/"+id+"/publish/wechat", nil)
	if len(wechat.drafts) != 1 {
		t.Errorf("drafts = %v", wechat.drafts)
	}
	for _, name := range []string{"cowrite%3A..%2Findex.db", "cowrite%3Aindex.db"} {
		if rec := e.do("GET", "/api/posts/"+id+"/files/"+name, nil, nil); rec.Code != 404 {
			t.Errorf("%s: %d", name, rec.Code)
		}
	}
}
