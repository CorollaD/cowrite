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

func TestDeletePageKeepsSubpages(t *testing.T) {
	e := newTestEnv(t)
	e.write("posts/a.md", "# 甲\n")
	e.write("posts/a/b.md", "# 乙\n")
	e.sync()
	e.must(200, "DELETE", "/api/posts/"+e.items()["甲"].ID+"?purge=1", nil)
	if e.has("posts/a.md") || e.path("乙") != "posts/a/b.md" {
		t.Error("deleting a page touched the pages under it")
	}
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
