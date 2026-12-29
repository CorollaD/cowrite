package server

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/corollad/cowrite/internal/workspace"
)

func (e *testEnv) path(title string) string {
	e.t.Helper()
	return filepath.ToSlash(e.items()[title].Path)
}

func (e *testEnv) order() workspace.Order {
	e.t.Helper()
	return decode[workspace.Order](e.t, e.do("GET", "/api/order", nil, nil))
}

func (e *testEnv) refused(method, path string, body any) {
	e.t.Helper()
	if rec := e.do(method, path, body, nil); rec.Code != 400 {
		e.t.Errorf("%s %s %v: %d %s, want 400", method, path, body, rec.Code, rec.Body)
	}
}

func TestMovePageTakesSubpages(t *testing.T) {
	e := newTestEnv(t)
	e.write("posts/书.md", "# 书\n")
	e.write("posts/书/章.md", "# 章\n")
	e.write("posts/书/章/节.md", "# 节\n\n![](images/a.png)\n")
	e.write("posts/书/章/images/a.png", "a")
	e.write("posts/书/藏.md", "# 藏\n")
	e.write("posts/别处/x.md", "# 别处\n")
	e.sync()
	before := e.items()
	e.must(200, "DELETE", "/api/posts/"+before["藏"].ID, nil) // off the list, file kept
	move := "/api/posts/" + before["书"].ID + "/move"

	e.refused("POST", move, map[string]string{"dir": "posts/书"})
	e.refused("POST", move, map[string]string{"dir": "posts/书/章"})

	// Under a page that has none yet.
	e.must(200, "POST", move, map[string]string{"dir": "posts/别处/x"})
	for title, want := range map[string]string{
		"书": "posts/别处/x/书.md", "章": "posts/别处/x/书/章.md", "节": "posts/别处/x/书/章/节.md",
	} {
		if got := e.path(title); got != want {
			t.Errorf("%s is at %q, want %q", title, got, want)
		}
		if e.items()[title].ID != before[title].ID {
			t.Errorf("%s has a new ID", title)
		}
	}
	if !e.has("posts/别处/x/书/章/images/a.png") || e.has("posts/书") {
		t.Error("the folder did not move as a whole")
	}
	if _, ok := e.items()["藏"]; ok || !e.has("posts/别处/x/书/藏.md") {
		t.Error("a hidden subpage came back, or its file is gone")
	}

	// Renamed, the folder keeps up.
	e.must(200, "POST", move, map[string]string{"name": "小说"})
	if got := e.path("章"); got != "posts/别处/x/小说/章.md" {
		t.Errorf("after rename: %s", got)
	}
}

func TestRenamePageShowingImagesOfItsFolder(t *testing.T) {
	e := newTestEnv(t)
	e.write("posts/a.md", "# 甲\n\n![](a/p.png)\n")
	e.write("posts/a/p.png", "p")
	e.write("posts/a/b.md", "# 乙\n")
	e.sync()
	move := "/api/posts/" + e.items()["甲"].ID + "/move"
	e.refused("POST", move, map[string]string{"name": "c"}) // the image would be at c/p.png
	e.must(200, "POST", move, map[string]string{"dir": "posts/d"})
	if !e.has("posts/d/a.md") || !e.has("posts/d/a/p.png") || !e.has("posts/d/a/b.md") {
		t.Error("move left something behind")
	}
}

// A page must not take over a folder that happens to have its name.
func TestPagesDoNotAdoptFolders(t *testing.T) {
	e := newTestEnv(t)
	e.write("posts/笔记/x.md", "# 旧\n")
	e.write("posts/k/笔记.md", "# 要移动的\n")
	e.write("posts/page.md", "# 页\n")
	e.write("posts/k/page/y.md", "# 丁\n")
	e.sync()

	made := decode[postDetail](t, e.do("POST", "/api/posts", map[string]string{"title": "笔记", "body": "# 笔记\n", "dir": "posts"}, nil))
	if got := filepath.ToSlash(made.Path); got != "posts/笔记-2.md" {
		t.Errorf("new page at %s", got)
	}
	e.must(200, "POST", "/api/posts/"+e.items()["要移动的"].ID+"/move", map[string]string{"dir": "posts"})
	if got := e.path("要移动的"); got != "posts/笔记-3.md" {
		t.Errorf("moved page at %s", got)
	}
	e.refused("POST", "/api/folders", map[string]string{"parent": "posts", "name": "page"})
	e.refused("POST", "/api/folders/move", map[string]string{"path": "posts/k/page", "parent": "posts", "name": "page"})

	// A page of its own under it is what the folder is for.
	sub := decode[postDetail](t, e.do("POST", "/api/posts", map[string]string{"title": "子", "body": "# 子\n", "dir": "posts/page"}, nil))
	if got := filepath.ToSlash(sub.Path); got != "posts/page/子.md" {
		t.Errorf("subpage at %s", got)
	}
}

func (e *testEnv) trash() []workspace.Trashed {
	e.t.Helper()
	return decode[[]workspace.Trashed](e.t, e.do("GET", "/api/trash", nil, nil))
}

func (e *testEnv) restore(id string) string {
	e.t.Helper()
	return decode[map[string]string](e.t, e.do("POST", "/api/trash/"+id+"/restore", nil, nil))["path"]
}

func TestDeletePageWithSubpages(t *testing.T) {
	e := newTestEnv(t)
	e.write("posts/a.md", "# 甲\n\n[乙](a/b.md)\n")
	e.write("posts/a/b.md", "# 乙\n\n深处的字\n")
	e.write("posts/a/b/c.md", "# 丙\n")
	e.write("posts/z.md", "# 旁边\n")
	e.sync()
	before := e.items()
	e.must(200, "DELETE", "/api/posts/"+before["甲"].ID+"?purge=1", nil)
	list := e.trash()
	if e.has("posts/a.md") || e.has("posts/a") || len(e.list()) != 1 || len(list) != 1 || list[0].Pages != 2 || list[0].Title != "甲" {
		t.Fatalf("after deleting: %+v, %+v", e.items(), list)
	}
	if hits := e.must(200, "GET", "/api/search?q=深处", nil); strings.Contains(hits, "postId") {
		t.Errorf("a deleted subpage is found: %s", hits)
	}
	if got := e.restore(list[0].ID); got != "posts/a.md" || len(e.trash()) != 0 {
		t.Errorf("restored to %s", got)
	}
	for title, p := range before {
		if now := e.items()[title]; now.ID != p.ID || now.Path != p.Path {
			t.Errorf("%s came back as %+v", title, now)
		}
	}

	// Its place is taken: it and what is under it get the same new name.
	e.must(200, "DELETE", "/api/posts/"+before["甲"].ID+"?purge=1", nil)
	e.write("posts/a/new.md", "# 新\n")
	e.sync()
	if got := e.restore(e.trash()[0].ID); got != "posts/a-2.md" || e.path("丙") != "posts/a-2/b/c.md" || e.path("新") != "posts/a/new.md" {
		t.Errorf("restored to %s: %+v", got, e.items())
	}
}

func TestDeleteFolder(t *testing.T) {
	e := newTestEnv(t)
	e.write("posts/书/a.md", "# 甲\n\n![](images/x.png)\n")
	e.write("posts/书/images/x.png", "x")
	e.write("posts/书/trashed.json", "{}")
	e.write("posts/书/深/b.md", "# 乙\n")
	e.write("posts/图/y.png", "y")
	e.write("posts/top.md", "# 上\n\n![](图/y.png)\n")
	e.sync()
	before := e.items()
	e.must(200, "PUT", "/api/posts/"+before["甲"].ID+"/title", map[string]string{"title": "新甲"})
	e.refused("DELETE", "/api/folders", map[string]string{"path": "posts/图"})
	e.refused("DELETE", "/api/folders", map[string]string{"path": "posts/没有"})
	e.must(200, "DELETE", "/api/folders", map[string]string{"path": "posts/书"})
	list := e.trash()
	if e.has("posts/书") || len(e.list()) != 1 || len(list) != 1 || !list[0].Folder || list[0].Pages != 2 {
		t.Fatalf("after deleting: %+v, %+v", e.items(), list)
	}
	if v := e.must(200, "GET", "/api/posts/"+before["乙"].ID+"/versions", nil); !strings.Contains(v, "manual") {
		t.Errorf("no version kept: %s", v)
	}
	if text := e.must(200, "GET", "/api/trash/"+list[0].ID, nil); !strings.Contains(text, "深/b.md") {
		t.Errorf("listing: %s", text)
	}
	if got := e.restore(list[0].ID); got != "posts/书" || !e.has("posts/书/images/x.png") || !e.has("posts/书/trashed.json") || e.items()["乙"].ID != before["乙"].ID {
		t.Errorf("restored to %s: %+v", got, e.items())
	}

	// Not where it would become the pages under a page.
	e.must(200, "DELETE", "/api/folders", map[string]string{"path": "posts/书"})
	e.write("posts/书.md", "# 书页\n")
	e.sync()
	if got := e.restore(e.trash()[0].ID); got != "posts/书-2" {
		t.Errorf("restored to %s", got)
	}
	e.must(200, "DELETE", "/api/folders", map[string]string{"path": "posts/书-2"})
	e.must(204, "DELETE", "/api/trash/"+e.trash()[0].ID, nil)
	if left, _ := os.ReadDir(filepath.Join(e.dir, ".cowrite", "trash")); len(left) != 0 {
		t.Errorf("left in the trash: %v", left)
	}

	// The last article going does not take its folder along.
	e.write("posts/夹/only.md", "# 独\n")
	e.sync()
	e.must(200, "DELETE", "/api/posts/"+e.items()["独"].ID+"?purge=1", nil)
	if !e.has("posts/夹") {
		t.Error("the folder is gone too")
	}
	e.must(201, "POST", "/api/folders", map[string]any{"parent": "posts", "name": "夹", "number": true})
	if !e.has("posts/夹 2") {
		t.Error("no numbered folder")
	}
}

func TestSections(t *testing.T) {
	e := newTestEnv(t)
	want := func(names ...string) {
		t.Helper()
		if got := decode[[]string](t, e.do("GET", "/api/sections", nil, nil)); !slices.Equal(got, names) {
			t.Errorf("sections: %v, want %v", got, names)
		}
	}
	want()
	for range 2 {
		e.must(201, "POST", "/api/folders", map[string]any{"parent": "posts", "name": "工作", "number": true, "section": true})
	}
	e.write("posts/生活/a.md", "# 甲\n")
	e.sync()
	want("工作", "工作 2")
	e.must(204, "PUT", "/api/sections", map[string]any{"names": []string{"工作", "生活", "工作 2"}})
	for _, bad := range []string{"没有", "..", "生活/x", ".cowrite", "", "a.md"} {
		e.refused("PUT", "/api/sections", map[string]any{"names": []string{bad}})
	}
	e.refused("PUT", "/api/sections", map[string]any{"names": []string{"工作", "工作"}})

	// Renamed it stays one, and deleted it can come back to its place.
	e.must(200, "POST", "/api/folders/move", map[string]string{"path": "posts/生活", "parent": "posts", "name": "日子"})
	want("工作", "日子", "工作 2")
	e.must(200, "DELETE", "/api/folders", map[string]string{"path": "posts/日子"})
	want("工作", "工作 2")
	e.write("posts/日子/b.md", "# 乙\n")
	e.sync()
	want("工作", "工作 2")
	if got := e.restore(e.trash()[0].ID); got != "posts/日子-2" || e.path("甲") != "posts/日子-2/a.md" {
		t.Errorf("restored to %s", got)
	}
	want("工作", "日子-2", "工作 2")

	// Put into another folder, it is one no more.
	e.must(200, "POST", "/api/folders/move", map[string]string{"path": "posts/工作 2", "parent": "posts/工作", "name": "工作 2"})
	want("工作", "日子-2")
}

// Deleting the articles leaves the sections, which are in the same folder.
func TestDeleteLoose(t *testing.T) {
	e := newTestEnv(t)
	all := map[string]string{"path": "posts"}
	e.refused("DELETE", "/api/folders", all)
	e.write("posts/a.md", "# 甲\n\n![](images/x.png)\n")
	e.write("posts/a/b.md", "# 乙\n")
	e.write("posts/images/x.png", "x")
	e.write("posts/夹/c.md", "# 丙\n")
	e.write("posts/工作/d.md", "# 丁\n\n![](../images/x.png)\n")
	e.write("posts/.keep/x", "x")
	e.sync()
	e.must(204, "PUT", "/api/sections", map[string]any{"names": []string{"工作"}})
	e.refused("DELETE", "/api/folders", all) // the image is used in the section
	if !e.has("posts/a.md") || len(e.trash()) != 0 {
		t.Fatal("refused, but something was deleted")
	}
	e.write("posts/工作/d.md", "# 丁\n")
	e.sync()
	before := e.items()

	e.must(200, "DELETE", "/api/folders", all)
	list := e.trash()
	if len(e.list()) != 1 || !e.has("posts/工作/d.md") || !e.has("posts/.keep/x") || e.has("posts/images") || e.has("posts/a") ||
		len(list) != 1 || list[0].Pages != 3 || !list[0].Folder {
		t.Fatalf("after deleting: %+v, %+v", e.items(), list)
	}
	if v := e.must(200, "GET", "/api/posts/"+before["丙"].ID+"/versions", nil); !strings.Contains(v, "manual") {
		t.Errorf("no version kept: %s", v)
	}
	if got := e.restore(list[0].ID); got != "posts" || len(e.trash()) != 0 || !e.has("posts/images/x.png") {
		t.Errorf("restored to %s", got)
	}
	for title, p := range before {
		if now := e.items()[title]; now.ID != p.ID || now.Path != p.Path {
			t.Errorf("%s came back as %+v", title, now)
		}
	}

	// With a name taken since, all of it goes into a folder, still together.
	e.must(200, "DELETE", "/api/folders", all)
	e.write("posts/images/x.png", "another")
	e.sync()
	if got := e.restore(e.trash()[0].ID); got != "posts/我的文章" || e.path("乙") != "posts/我的文章/a/b.md" ||
		e.read("posts/我的文章/images/x.png") != "x" || e.read("posts/images/x.png") != "another" {
		t.Errorf("restored to %s: %+v", got, e.items())
	}
	if left, _ := os.ReadDir(filepath.Join(e.dir, ".cowrite", "trash")); len(left) != 0 {
		t.Errorf("left in the trash: %v", left)
	}
}

func TestDeleteInOpenedFolder(t *testing.T) {
	e := newTestEnv(t)
	dir := e.openFolder(map[string]string{
		"sub/a.md": "# 甲\n", "sub/main.go": "package main", "sub/.git/x": "x",
		"p.md": "# 页\n", "p/q.md": "# 下\n",
	})
	before := e.items()
	e.must(204, "PUT", "/api/posts/"+before["甲"].ID+"/mark", map[string]any{"favorite": true})
	e.must(200, "DELETE", "/api/folders", map[string]string{"path": filepath.Join(dir, "sub")})
	e.must(200, "DELETE", "/api/posts/"+before["页"].ID+"?purge=1", nil)
	list := e.trash()
	if isThere(dir, "sub") || isThere(dir, "p") || len(e.list()) != 0 || len(list) != 2 {
		t.Fatalf("after deleting: %+v, %+v", e.items(), list)
	}
	e.must(204, "DELETE", "/api/opened", map[string]string{"path": dir})
	e.refused("POST", "/api/trash/"+list[0].ID+"/restore", nil)
	e.open(dir)
	for _, item := range list {
		e.restore(item.ID)
	}
	if now := e.items(); !isThere(dir, "sub/main.go") || !isThere(dir, "sub/.git/x") || len(now) != 3 ||
		now["甲"].ID != before["甲"].ID || !now["甲"].Favorite {
		t.Errorf("restored: %+v", now)
	}

	// What holds the workspace, or something opened by itself, stays.
	e.open(filepath.Join(dir, "sub"))
	e.sync()
	e.refused("DELETE", "/api/folders", map[string]string{"path": filepath.Join(dir, "sub")})
}

func TestRenameTitle(t *testing.T) {
	e := newTestEnv(t)
	e.write("posts/a.md", "---\ntitle: 甲\nmine: keep\n---\n\n# 甲\n\n正文\n")
	e.write("posts/b.md", "# 乙\n\n[甲](a.md)\n")
	dir := e.openFolder(map[string]string{"c.md": "没有标题的正文\n", "d.md": "---\ntitle: 丁\n---\n\n正文\n"})
	e.sync()
	items := e.items()
	rename := func(title, to string) {
		t.Helper()
		e.must(200, "PUT", "/api/posts/"+items[title].ID+"/title", map[string]string{"title": to})
	}
	rename("甲", "  新 名 ")
	if got := readFile(t, e.dir, "posts/a.md"); !strings.Contains(got, "# 新 名\n\n正文") || !strings.Contains(got, "mine: keep") {
		t.Errorf("renamed: %q", got)
	}
	if b := decode[postDetail](t, e.do("GET", "/api/posts/"+items["乙"].ID, nil, nil)); !strings.Contains(b.Body, "[新 名](a.md)") {
		t.Errorf("link: %q", b.Body)
	}
	for title := range items {
		if strings.HasPrefix(title, "没有标题") {
			rename(title, "丙")
		}
	}
	if got := readFile(t, dir, "c.md"); got != "# 丙\n\n没有标题的正文\n" {
		t.Errorf("renamed opened file: %q", got)
	}
	e.refused("PUT", "/api/posts/"+items["丁"].ID+"/title", map[string]string{"title": "x"})
}

func TestOrder(t *testing.T) {
	e := newTestEnv(t)
	for _, f := range []string{"a", "b", "c", "b/x", "b/y", "z/q"} {
		e.write("posts/"+f+".md", "# "+f+"\n")
	}
	e.sync()
	if got := e.order(); len(got) != 0 {
		t.Errorf("order before any: %v", got)
	}
	set := func(dir string, names ...string) {
		t.Helper()
		e.must(204, "PUT", "/api/order", map[string]any{"dir": dir, "names": names})
	}
	want := func(dir string, names ...string) {
		t.Helper()
		if got := e.order()[dir]; !slices.Equal(got, names) {
			t.Errorf("order of %s: %v, want %v", dir, got, names)
		}
	}
	set("posts", "c.md", "b.md", "b.md", "gone.md", "a.md", "z")
	want("posts", "c.md", "b.md", "a.md", "z")
	set("posts/b", "y.md", "x.md")

	id := e.items()["b"].ID
	e.must(200, "POST", "/api/posts/"+id+"/move", map[string]string{"name": "B2"})
	want("posts", "c.md", "B2.md", "a.md", "z")
	want("posts/B2", "y.md", "x.md")

	e.must(200, "POST", "/api/posts/"+id+"/move", map[string]string{"dir": "posts/z"})
	want("posts", "c.md", "a.md", "z")
	want("posts/z/B2", "y.md", "x.md")

	e.must(200, "POST", "/api/folders/move", map[string]string{"path": "posts/z", "parent": "posts", "name": "w"})
	want("posts", "c.md", "a.md", "w")
	want("posts/w/B2", "y.md", "x.md")

	set("posts")
	if _, ok := e.order()["posts"]; ok {
		t.Error("order not cleared")
	}
	for _, body := range []map[string]any{
		{"dir": "posts/../.cowrite", "names": []string{}}, {"dir": "posts", "names": []string{"../a.md"}}, {"dir": "/tmp", "names": []string{}},
	} {
		e.refused("PUT", "/api/order", body)
	}
	// Damaged, only the arrangement is lost.
	e.write(".cowrite/order.json", "{oops")
	set("posts/w", "q.md")
	want("posts/w", "q.md")
}

func (e *testEnv) read(rel string) string {
	e.t.Helper()
	data, err := os.ReadFile(filepath.Join(e.ws.Root, filepath.FromSlash(rel)))
	if err != nil {
		e.t.Fatal(err)
	}
	return string(data)
}

func TestMovesRewriteLinks(t *testing.T) {
	e := newTestEnv(t)
	e.write("posts/书.md", "# 书\n\n[章](书/章.md) [外](别处/x.md#节) ![图](a.png) [断](没有.md)\n")
	e.write("posts/书/章.md", "# 章\n\n[上](../书.md \"标题\")\n")
	e.write("posts/别处/x.md", "# 外\n\n[书](../书.md)\n\n````\n```\n[书](../书.md)\n````\n\n[章](../%E4%B9%A6/章.md) [网](https://a.com/书.md)\n")
	e.write("posts/藏.md", "# 藏\n\n[书](书.md)\n")
	e.write("posts/无关.md", "# 无关\n\n[外](./别处/x.md)\n")
	e.sync()
	e.must(200, "DELETE", "/api/posts/"+e.items()["藏"].ID, nil)
	unrelated := e.read("posts/无关.md")
	ch := e.srv.events.subscribe()
	defer e.srv.events.unsubscribe(ch)

	contains := func(rel string, want ...string) {
		t.Helper()
		got := e.read(rel)
		for _, s := range want {
			if !strings.Contains(got, s) {
				t.Errorf("%s: no %q in:\n%s", rel, s, got)
			}
		}
	}
	move := "/api/posts/" + e.items()["书"].ID + "/move"
	r := decode[relinked](t, e.do("POST", move, map[string]string{"dir": "posts/别处", "name": "小 说"}, nil))
	if r.Relinked != 4 || r.LinksLeft {
		t.Errorf("reported %+v", r)
	}
	contains("posts/别处/小 说.md", "[章](小%20说/章.md)", "[外](x.md#节)", "[断](没有.md)")
	contains("posts/别处/小 说/章.md", "[上](../小%20说.md \"标题\")")
	contains("posts/别处/x.md", "[书](小%20说.md)\n\n````\n```\n[书](../书.md)\n````", "[章](小%20说/章.md)", "https://a.com/书.md")
	contains("posts/藏.md", "[书](别处/小%20说.md)")
	if e.read("posts/无关.md") != unrelated {
		t.Error("a page with nothing to update was written")
	}
	if _, ok := e.items()["藏"]; ok {
		t.Error("updating a link brought a hidden page back")
	}
	select {
	case msg := <-ch:
		if !strings.Contains(string(msg), e.items()["外"].ID) {
			t.Errorf("event %s", msg)
		}
	default:
		t.Error("open pages were not told")
	}

	r = decode[relinked](t, e.do("POST", "/api/folders/move", map[string]string{"path": "posts/别处", "parent": "posts", "name": "归档"}, nil))
	if r.Relinked != 2 {
		t.Errorf("folder: %+v", r)
	}
	contains("posts/无关.md", "[外](归档/x.md)")
	contains("posts/藏.md", "[书](归档/小%20说.md)")
	contains("posts/归档/x.md", "[书](小%20说.md)")
}

func TestTitleChangeUpdatesLinks(t *testing.T) {
	e := newTestEnv(t)
	e.write("posts/a.md", "# 三体\n")
	e.write("posts/b.md", "# 乙\n\n[三体](a.md) [那本书](a.md) [三体](c.md)\n")
	e.write("posts/c.md", "# 丙\n")
	e.sync()
	a, b := e.items()["三体"].ID, e.items()["乙"].ID
	save := func(body string) {
		t.Helper()
		d := decode[postDetail](t, e.do("GET", "/api/posts/"+a, nil, nil))
		e.must(200, "PUT", "/api/posts/"+a, map[string]string{"body": body, "baseHash": d.Hash})
	}
	was := e.read("posts/b.md")
	save("")
	e.must(200, "GET", "/api/posts/"+b, nil) // no title to show yet
	save("# 那")
	save("# 三体[全集]\n")
	if e.read("posts/b.md") != was {
		t.Error("links were changed while the title was being typed")
	}
	d := decode[postDetail](t, e.do("GET", "/api/posts/"+b, nil, nil))
	if want := `[三体\[全集\]](a.md) [那本书](a.md) [三体](c.md)`; !strings.Contains(d.Body, want) {
		t.Errorf("got %s", d.Body)
	}
	if d.Hash != workspace.HashContent([]byte(e.read("posts/b.md"))) {
		t.Error("loaded from before the change")
	}
	// What is left is done when quitting.
	save("# 四体\n")
	e.srv.updateLinkTitles("")
	if !strings.Contains(e.read("posts/b.md"), "[四体](a.md)") {
		t.Error("not updated on quitting")
	}
}

// A new article goes to the top of the tree, not into folders by date, and
// does not take over a folder that has its name.
func TestNewArticleGoesToTheTop(t *testing.T) {
	e := newTestEnv(t)
	e.must(201, "POST", "/api/folders", map[string]string{"parent": "posts", "name": "读书"})
	for title, want := range map[string]string{"随笔": "posts/随笔.md", "读书": "posts/读书-2.md"} {
		if got := filepath.ToSlash(e.createPost(title, "正文").Path); got != want {
			t.Errorf("%s is at %s, want %s", title, got, want)
		}
	}
}
