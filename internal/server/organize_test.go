package server

import (
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/corollad/cowrite/internal/store"
	"github.com/corollad/cowrite/internal/workspace"
)

func (e *testEnv) write(rel, content string) {
	e.t.Helper()
	path := filepath.Join(e.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func (e *testEnv) has(rel string) bool {
	_, err := os.Stat(filepath.Join(e.dir, filepath.FromSlash(rel)))
	return err == nil
}

// must sends a request that has to succeed with the given status.
func (e *testEnv) must(code int, method, path string, body any) string {
	e.t.Helper()
	rec := e.do(method, path, body, nil)
	if rec.Code != code {
		e.t.Fatalf("%s %s: %d %s, want %d", method, path, rec.Code, rec.Body, code)
	}
	return rec.Body.String()
}

func (e *testEnv) items() map[string]postItem {
	e.t.Helper()
	out := map[string]postItem{}
	for _, p := range decode[[]postItem](e.t, e.do("GET", "/api/posts", nil, nil)) {
		out[p.Title] = p
	}
	return out
}

func (e *testEnv) sync() {
	e.t.Helper()
	if err := e.srv.ix.Sync(); err != nil {
		e.t.Fatal(err)
	}
}

func TestMovePostTakesImages(t *testing.T) {
	e := newTestEnv(t)
	e.write("posts/a/one.md", "# 一\n\n![](images/own.png)\n\n![图][ref]\n\n![](images/shared.png)\n\n[ref]: images/%E5%9B%BE.png\n")
	e.write("posts/a/two.md", "# 二\n\n![](images/shared.png)\n")
	for _, n := range []string{"own", "图", "shared"} {
		e.write("posts/a/images/"+n+".png", n)
	}
	e.sync()
	id := e.items()["一"].ID

	e.must(200, "POST", "/api/posts/"+id+"/move", map[string]string{"dir": "posts/b/c"})
	for _, p := range []string{"posts/b/c/one.md", "posts/b/c/images/own.png", "posts/b/c/images/图.png",
		"posts/b/c/images/shared.png", "posts/a/images/shared.png"} {
		if !e.has(p) {
			t.Errorf("missing %s", p)
		}
	}
	for _, p := range []string{"posts/a/one.md", "posts/a/images/own.png", "posts/a/images/图.png"} {
		if e.has(p) {
			t.Errorf("left behind %s", p)
		}
	}
	if got := e.items()["一"]; got.ID != id || filepath.ToSlash(got.Path) != "posts/b/c/one.md" {
		t.Errorf("after move: %+v", got)
	}

	// A different image of the same name is not overwritten.
	e.write("posts/d/images/own.png", "something else")
	if rec := e.do("POST", "/api/posts/"+id+"/move", map[string]string{"dir": "posts/d"}, nil); rec.Code != 400 {
		t.Errorf("clashing image: %d %s", rec.Code, rec.Body)
	}
	if !e.has("posts/b/c/one.md") || !e.has("posts/b/c/images/own.png") {
		t.Error("refused move changed something")
	}
}

func TestMovePostNames(t *testing.T) {
	e := newTestEnv(t)
	e.write("posts/a/x.md", "# 甲\n")
	e.write("posts/b/x.md", "# 乙\n")
	e.write("posts/b/y.md", "# 丙\n")
	e.sync()
	id := e.items()["甲"].ID
	e.must(200, "POST", "/api/posts/"+id+"/move", map[string]string{"dir": "posts/b"})
	if got := filepath.ToSlash(e.items()["甲"].Path); got != "posts/b/x-2.md" {
		t.Errorf("moved to %s", got)
	}
	e.must(200, "POST", "/api/posts/"+id+"/move", map[string]string{"name": "新名字"})
	if !e.has("posts/b/新名字.md") {
		t.Error("not renamed")
	}
	for _, body := range []map[string]string{
		{"name": "y"}, {"name": "../z"}, {"name": ".hidden"}, {"name": "a/b"},
		{"dir": "posts/../.cowrite"}, {"dir": "/tmp"}, {"dir": "templates"}, {"dir": "posts/.x"}, {"dir": "posts/b/x.md"},
	} {
		if rec := e.do("POST", "/api/posts/"+id+"/move", body, nil); rec.Code != 400 {
			t.Errorf("%v: %d %s", body, rec.Code, rec.Body)
		}
	}
	if !e.has("posts/b/新名字.md") || !e.has("posts/b/y.md") {
		t.Error("a refused rename moved something")
	}
}

func TestFolders(t *testing.T) {
	e := newTestEnv(t)
	e.must(201, "POST", "/api/folders", map[string]string{"parent": "posts", "name": "专栏"})
	e.must(201, "POST", "/api/folders", map[string]string{"parent": "posts/专栏", "name": "空"})
	e.write("posts/有文章/a.md", "# 甲\n")
	e.write("posts/有文章/hidden.md", "# 隐藏\n")
	e.sync()
	got := decode[[]string](t, e.do("GET", "/api/folders", nil, nil))
	if !slices.Equal(got, []string{"posts/专栏", "posts/专栏/空"}) {
		t.Errorf("empty folders: %v", got)
	}

	items := e.items()
	id := items["甲"].ID
	e.must(200, "DELETE", "/api/posts/"+items["隐藏"].ID, nil)
	e.must(200, "POST", "/api/folders/move", map[string]string{"path": "posts/有文章", "parent": "posts/专栏", "name": "改名"})
	items = e.items()
	if p := items["甲"]; p.ID != id || filepath.ToSlash(p.Path) != "posts/专栏/改名/a.md" {
		t.Errorf("after folder move: %+v", p)
	}
	if _, ok := items["隐藏"]; ok {
		t.Error("a hidden post came back")
	}

	for _, c := range []struct {
		method, path string
		body         map[string]string
	}{
		{"POST", "/api/folders/move", map[string]string{"path": "posts/专栏", "parent": "posts/专栏/空", "name": "x"}},
		{"POST", "/api/folders/move", map[string]string{"path": "posts", "parent": "posts", "name": "x"}},
		{"POST", "/api/folders/move", map[string]string{"path": "posts/专栏/空", "parent": "posts/专栏", "name": "改名"}},
		{"POST", "/api/folders", map[string]string{"parent": "posts", "name": "专栏"}},
		{"POST", "/api/folders", map[string]string{"parent": ".cowrite", "name": "x"}},
	} {
		if rec := e.do(c.method, c.path, c.body, nil); rec.Code != 400 {
			t.Errorf("%s %s %v: %d", c.method, c.path, c.body, rec.Code)
		}
	}
	e.must(200, "DELETE", "/api/folders", map[string]string{"path": "posts/专栏/空"})
	if e.has("posts/专栏/空") || !e.has("posts/专栏/改名/a.md") {
		t.Error("removed the wrong folder")
	}
}

func TestMoveFolderKeepsImagesOfArticlesAbove(t *testing.T) {
	e := newTestEnv(t)
	e.write("posts/a.md", "# 甲\n\n![](pics/x.png)\n")
	e.write("posts/pics/x.png", "x")
	e.sync()
	rec := e.do("POST", "/api/folders/move", map[string]string{"path": "posts/pics", "parent": "posts", "name": "y"}, nil)
	if rec.Code != 400 || !e.has("posts/pics/x.png") {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

func TestTrash(t *testing.T) {
	e := newTestEnv(t)
	p := e.createPost("要删的", "正文在这里")
	e.must(200, "DELETE", "/api/posts/"+p.ID+"?purge=1", nil)
	if e.has(p.Path) {
		t.Fatal("file still in posts")
	}
	list := decode[[]workspace.Trashed](t, e.do("GET", "/api/trash", nil, nil))
	if len(list) != 1 || list[0].Title != "要删的" {
		t.Fatalf("trash: %+v", list)
	}
	if body := e.must(200, "GET", "/api/trash/"+list[0].ID, nil); !strings.Contains(body, "正文在这里") {
		t.Errorf("trashed text: %s", body)
	}

	// Its place has been taken meanwhile.
	e.write(p.Path, "# 占位\n")
	e.must(200, "POST", "/api/trash/"+list[0].ID+"/restore", nil)
	back := decode[postDetail](t, e.do("GET", "/api/posts/"+p.ID, nil, nil))
	if back.Path == p.Path || !strings.Contains(back.Body, "正文在这里") {
		t.Errorf("restored: %+v", back)
	}

	e.must(200, "DELETE", "/api/posts/"+p.ID+"?purge=1", nil)
	list = decode[[]workspace.Trashed](t, e.do("GET", "/api/trash", nil, nil))
	e.must(204, "DELETE", "/api/trash/"+list[0].ID, nil)
	if list := decode[[]workspace.Trashed](t, e.do("GET", "/api/trash", nil, nil)); len(list) != 0 {
		t.Errorf("still in trash: %+v", list)
	}
	for _, id := range []string{"..", "x", list[0].ID} {
		if rec := e.do("DELETE", "/api/trash/"+id, nil, nil); rec.Code < 400 {
			t.Errorf("purge %q: %d", id, rec.Code)
		}
	}
}

func TestMeta(t *testing.T) {
	e := newTestEnv(t)
	e.write("posts/a.md", "---\ntitle: 甲\ncustom: keep\nsummary: 旧\n---\n\n# 甲\n\n正文\n")
	e.sync()
	id := e.items()["甲"].ID
	post := decode[postDetail](t, e.do("GET", "/api/posts/"+id, nil, nil))
	body := map[string]any{"tags": []string{"写作", " 写作 ", ""}, "cover": "images/c.png", "summary": "新摘要", "baseHash": post.Hash}
	e.must(200, "PUT", "/api/posts/"+id+"/meta", body)

	m := decode[postMeta](t, e.do("GET", "/api/posts/"+id+"/meta", nil, nil))
	if !slices.Equal(m.Tags, []string{"写作"}) || m.Cover != "images/c.png" || m.Summary != "新摘要" {
		t.Errorf("meta: %+v", m)
	}
	if data, _ := os.ReadFile(filepath.Join(e.dir, "posts/a.md")); !strings.Contains(string(data), "custom: keep") {
		t.Errorf("lost a field:\n%s", data)
	}
	if after := decode[postDetail](t, e.do("GET", "/api/posts/"+id, nil, nil)); after.Body != post.Body {
		t.Errorf("body changed: %q", after.Body)
	}
	if rec := e.do("PUT", "/api/posts/"+id+"/meta", body, nil); rec.Code != http.StatusConflict {
		t.Errorf("stale hash: %d", rec.Code)
	}
}

func TestMarksAndBoard(t *testing.T) {
	e := newTestEnv(t)
	p := e.createPost("看板", "正文")
	if got := e.items()["看板"]; got.Stage != stageDraft || got.Favorite {
		t.Errorf("new post: %+v", got)
	}
	e.must(204, "PUT", "/api/posts/"+p.ID+"/mark", map[string]any{"favorite": true})
	e.must(204, "PUT", "/api/posts/"+p.ID+"/mark", map[string]any{"stage": stageReady})
	if got := e.items()["看板"]; got.Stage != stageReady || !got.Favorite {
		t.Errorf("marked: %+v", got)
	}
	if rec := e.do("PUT", "/api/posts/"+p.ID+"/mark", map[string]any{"stage": "x"}, nil); rec.Code != 400 {
		t.Errorf("bad stage: %d", rec.Code)
	}

	for _, r := range []store.PublishRecord{
		{Platform: "wechat", Status: "draft", ContentHash: "old", CreatedAt: 1 << 33},
		{Platform: "zhihu", Status: "failed", CreatedAt: 1 << 33},
	} {
		r.PostID = p.ID
		if err := e.srv.db.AddPublishRecord(&r); err != nil {
			t.Fatal(err)
		}
	}
	got := e.items()["看板"]
	if got.Stage != stageSent || len(got.Published) != 1 || !got.Published[0].Changed || !got.Published[0].Pending {
		t.Errorf("sent: %+v", got)
	}
}

func TestPublishingIsConfirmed(t *testing.T) {
	e := newTestEnv(t)
	p := e.createPost("确认", "正文")
	send := func(platform, status string, at int64) string {
		t.Helper()
		r := store.PublishRecord{PostID: p.ID, Platform: platform, Status: status, RemoteURL: "https://editor/", CreatedAt: at}
		if err := e.srv.db.AddPublishRecord(&r); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("/api/posts/%s/publishes/%d/confirm", p.ID, r.ID)
	}
	check := func(when, stage string, pending int) {
		t.Helper()
		got, n := e.items()["确认"], 0
		for _, on := range got.Published {
			if on.Pending {
				n++
			}
			if on.URL == "https://editor/" {
				t.Errorf("%s: the editor passes for the article", when)
			}
		}
		if got.Stage != stage || n != pending {
			t.Errorf("%s: %+v", when, got)
		}
	}
	now := time.Now().Unix()
	wechat, zhihu := send("wechat", "draft", now-20), send("zhihu", "filled", now-10)
	failed := send("juejin", "failed", now-10)
	check("sent", stageSent, 2)

	for _, bad := range []string{"javascript:alert(1)", "zhihu.com/p/1", "https://"} {
		if rec := e.do("POST", zhihu, map[string]string{"url": bad}, nil); rec.Code != 400 {
			t.Errorf("%s: %d", bad, rec.Code)
		}
	}
	if rec := e.do("POST", failed, map[string]string{}, nil); rec.Code != 404 {
		t.Errorf("confirmed a failure: %d", rec.Code)
	}
	e.must(204, "PUT", "/api/posts/"+p.ID+"/mark", map[string]any{"stage": stageDraft, "favorite": true})
	check("moved back", stageDraft, 2)
	e.must(204, "POST", zhihu, map[string]string{"url": " https://zhuanlan.zhihu.com/p/1 "})
	check("one confirmed", stageSent, 1)
	e.must(204, "POST", wechat, map[string]string{})
	check("both confirmed", stagePublished, 0)
	got := e.items()["确认"]
	urls := map[string]string{}
	for _, on := range got.Published {
		urls[on.Platform] = on.URL
	}
	if urls["zhihu"] != "https://zhuanlan.zhihu.com/p/1" || urls["wechat"] != "" || !got.Favorite {
		t.Errorf("confirmed: %+v", got)
	}

	// Sending it again has to be confirmed again, which moving the card does.
	send("zhihu", "filled", now-5)
	check("sent again", stageSent, 1)
	e.must(204, "PUT", "/api/posts/"+p.ID+"/mark", map[string]any{"stage": stagePublished})
	e.must(204, "PUT", "/api/posts/"+p.ID+"/mark", map[string]any{"stage": stageReady})
	check("moved to published and on", stageReady, 0)
}

func TestTemplates(t *testing.T) {
	e := newTestEnv(t)
	e.must(201, "POST", "/api/templates", map[string]any{"name": "我的", "body": "# 标题 {{date}}\n", "tags": []string{"a: b"}})
	if rec := e.do("POST", "/api/templates", map[string]any{"name": "../x", "body": "x"}, nil); rec.Code != 400 {
		t.Errorf("bad name: %d", rec.Code)
	}
	list := decode[[]templateInfo](t, e.do("GET", "/api/templates", nil, nil))
	for _, tpl := range list {
		rec := e.do("POST", "/api/posts", createPostRequest{Template: tpl.Name, Dir: "posts/专栏"}, nil)
		if rec.Code != 201 {
			t.Fatalf("%s: %d %s", tpl.Name, rec.Code, rec.Body)
		}
		p := decode[postDetail](t, rec)
		if strings.Contains(p.Title+p.Body, "{{date}}") || len(p.Tags) != 1 ||
			!strings.HasPrefix(filepath.ToSlash(p.Path), "posts/专栏/") {
			t.Errorf("%s: %+v", tpl.Name, p)
		}
	}
	// Every file that comes with the app is listed: its folder is one of the
	// groups, and its name is not taken by another.
	files, err := fs.Glob(builtinTemplates, "templates/*/*.md")
	if err != nil || len(files) == 0 || len(list) != len(files)+1 {
		t.Errorf("%d templates for %d files (%v): %+v", len(list), len(files), err, list)
	}
	if list[0] != (templateInfo{Name: "我的"}) {
		t.Errorf("first template: %+v", list[0])
	}
	for _, tpl := range list[1:] {
		if !tpl.Builtin || tpl.Group == "" {
			t.Errorf("built-in without a group: %+v", tpl)
		}
	}
	if rec := e.do("DELETE", "/api/templates", map[string]any{"name": "周报"}, nil); rec.Code != 400 {
		t.Errorf("deleted a built-in: %d", rec.Code)
	}
	e.must(204, "DELETE", "/api/templates", map[string]any{"name": "我的"})
	if e.has("templates/我的.md") {
		t.Error("template still there")
	}
}

func TestCreateInOpenedFolder(t *testing.T) {
	e := newTestEnv(t)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	req := createPostRequest{Title: "外面", Body: "# 外面\n", Dir: dir}
	if rec := e.do("POST", "/api/posts", req, nil); rec.Code != 400 {
		t.Fatalf("folder not opened: %d", rec.Code)
	}
	if _, _, err := e.srv.ix.Open(dir); err != nil {
		t.Fatal(err)
	}
	p := decode[postDetail](t, e.do("POST", "/api/posts", req, nil))
	if data, err := os.ReadFile(p.Path); err != nil || string(data) != "# 外面\n" {
		t.Errorf("%v %q", err, data)
	}
}

// What cowrite keeps for an opened file goes along when its path changes.
func TestMoveOpenedFileKeepsSummary(t *testing.T) {
	e := newTestEnv(t)
	e.openFolder(map[string]string{"a.md": "# 甲\n"})
	id := e.items()["甲"].ID
	e.saveMeta(200, id, func(m *postMeta) { m.Summary = "摘要" })
	e.must(200, "POST", "/api/posts/"+id+"/move", map[string]string{"name": "b"})
	now := e.items()["甲"].ID
	if now == id {
		t.Fatal("the ID did not change")
	}
	if got := e.publishInfo(now).Summary; got != "摘要" {
		t.Errorf("summary after renaming = %q", got)
	}
}

func TestFilesWithAwkwardNames(t *testing.T) {
	e := newTestEnv(t)
	for _, name := range []string{"雨声 (1)", "a & b", "100%", "50%25", "a..b", "x+y"} {
		sound, image := name+".mp3", name+".png"
		e.write(".cowrite/sounds/"+sound, "x")
		e.write(".cowrite/materials/"+image, string(picture(t, 8)))
		// As encodeURIComponent writes it, which leaves brackets alone.
		at := "/api/sounds/" + strings.NewReplacer("%28", "(", "%29", ")", "+", "%2B", "&", "%26").Replace(url.PathEscape(sound))
		e.must(200, "GET", at, nil)
		e.must(204, "DELETE", at, nil)
		if isThere(e.dir, ".cowrite/sounds", sound) {
			t.Errorf("%s was not deleted", sound)
		}
		at = materialURL(userMaterialPrefix + image)
		e.must(200, "GET", at, nil)
		e.must(204, "DELETE", at, nil)
		if isThere(e.dir, ".cowrite/materials", image) {
			t.Errorf("%s was not deleted", image)
		}
	}
}

func TestRestoreVersionNotesTitle(t *testing.T) {
	e := newTestEnv(t)
	e.write("posts/a.md", "# 旧题\n")
	e.write("posts/b.md", "# 乙\n\n[新题](a.md)\n")
	e.sync()
	id := e.items()["旧题"].ID
	e.must(201, "POST", "/api/posts/"+id+"/versions", nil)
	hash := decode[struct{ Hash string }](t, e.do("GET", "/api/posts/"+id, nil, nil)).Hash
	e.must(200, "PUT", "/api/posts/"+id, map[string]string{"body": "# 新题\n", "baseHash": hash})
	e.srv.updateLinkTitles("")
	old := decode[[]struct{ ID int }](t, e.do("GET", "/api/posts/"+id+"/versions", nil, nil))
	at := fmt.Sprintf("/api/posts/%s/versions/%d/restore", id, old[len(old)-1].ID)
	e.must(200, "POST", at, map[string]string{})
	e.srv.updateLinkTitles("")
	if got := readFile(t, e.dir, "posts/b.md"); !strings.Contains(got, "[旧题](a.md)") {
		t.Errorf("link still shows the title from before: %q", got)
	}
}

func TestWorkspacePathWithSpecialCharacters(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "C#笔记 50% 你?好")
	if runtime.GOOS == "windows" {
		dir = filepath.Join(t.TempDir(), "C#笔记 50%")
	}
	newTestEnvAt(t, dir)
	if !isThere(dir, ".cowrite", "index.db") {
		t.Error("the index was not made in the workspace")
	}
}
