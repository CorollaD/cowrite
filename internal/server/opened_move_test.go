package server

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/corollad/cowrite/internal/workspace"
)

// openFolder makes a folder outside the workspace with the given files, and
// opens it.
func (e *testEnv) openFolder(files map[string]string) string {
	e.t.Helper()
	e.srv.cfg.DesktopKey = "k"
	dir, err := filepath.EvalSymlinks(e.t.TempDir())
	if err != nil {
		e.t.Fatal(err)
	}
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			e.t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			e.t.Fatal(err)
		}
	}
	if rec := e.open(dir); rec.Code != 200 {
		e.t.Fatalf("open: %d %s", rec.Code, rec.Body)
	}
	return dir
}

func readFile(t *testing.T, parts ...string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(parts...))
	if err != nil {
		t.Error(err)
	}
	return string(data)
}

func isThere(parts ...string) bool {
	_, err := os.Lstat(filepath.Join(parts...))
	return err == nil
}

func TestMoveOpenedFile(t *testing.T) {
	e := newTestEnv(t)
	head := "\xef\xbb\xbf---\r\nlayout: x\r\n---\r\n\r\n"
	dir := e.openFolder(map[string]string{
		"a.md":           head + "# 甲\r\n\r\n![](images/p.png) ![](../up.png) [乙](b.md) [表](data.csv)\r\n",
		"b.md":           "---\nk: [\n---\n# 乙\n\n[甲](a.md#x) [外](https://x.y/a.md)\n",
		"images/p.png":   "p",
		"data.csv":       "1,2",
		"part/other.md":  "# 丙\n",
		"part/notes.txt": "[甲](../a.md)",
	})
	if err := os.Chmod(filepath.Join(dir, "b.md"), 0o600); err != nil {
		t.Fatal(err)
	}
	id := e.items()["甲"].ID
	e.must(204, "PUT", "/api/posts/"+id+"/mark", map[string]any{"favorite": true})
	e.must(201, "POST", "/api/posts/"+id+"/versions", nil)

	var moved struct {
		ID, Path string
		IDs      map[string]string
		Relinked int
	}
	rec := e.do("POST", "/api/posts/"+id+"/move", map[string]string{"dir": filepath.ToSlash(filepath.Join(dir, "part"))}, nil)
	if rec.Code != 200 {
		t.Fatalf("move: %d %s", rec.Code, rec.Body)
	}
	moved = decode[struct {
		ID, Path string
		IDs      map[string]string
		Relinked int
	}](t, rec)
	if want := filepath.Join(dir, "part", "a.md"); moved.Path != want || moved.IDs[id] != moved.ID || moved.ID == id || moved.Relinked != 2 {
		t.Errorf("moved: %+v", moved)
	}
	if got, want := readFile(t, dir, "part", "a.md"), head+"# 甲\r\n\r\n![](images/p.png) ![](../up.png) [乙](../b.md) [表](../data.csv)\r\n"; got != want {
		t.Errorf("moved file:\n%q\nwant\n%q", got, want)
	}
	if got := readFile(t, dir, "b.md"); !strings.Contains(got, "[甲](part/a.md#x) [外](https://x.y/a.md)") || !strings.HasPrefix(got, "---\nk: [\n---\n") {
		t.Errorf("linking file: %q", got)
	}
	if info, err := os.Stat(filepath.Join(dir, "b.md")); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 { // which has no such modes
		t.Errorf("mode of the linking file changed: %v", info.Mode())
	}
	if readFile(t, dir, "part", "notes.txt") != "[甲](../a.md)" {
		t.Error("a file not in the list was changed")
	}
	if isThere(dir, "a.md") || !isThere(dir, "images/p.png") || !isThere(dir, "part/images/p.png") {
		t.Error("the image should be copied, and the file moved")
	}

	// What is kept about it came along.
	got := e.items()["甲"]
	if got.ID != moved.ID || !got.Favorite || len(e.list()) != 3 {
		t.Errorf("listed: %+v of %d", got, len(e.list()))
	}
	if v := e.must(200, "GET", "/api/posts/"+moved.ID+"/versions", nil); !strings.Contains(v, `"kind":"manual"`) {
		t.Errorf("versions: %s", v)
	}
	// A new file at the old place starts with nothing.
	if err := os.WriteFile(filepath.Join(dir, "a.md"), []byte("# 新\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.sync()
	if p := e.items()["新"]; p.ID != id || p.Favorite {
		t.Errorf("new file: %+v", p)
	}
	if v := e.must(200, "GET", "/api/posts/"+id+"/versions", nil); strings.Contains(v, "manual") {
		t.Errorf("new file has versions: %s", v)
	}
	// Back again, past what is there now.
	e.must(200, "POST", "/api/posts/"+moved.ID+"/move", map[string]string{"dir": dir})
	if p := e.items()["甲"]; p.Path != filepath.Join(dir, "a-2.md") || !p.Favorite {
		t.Errorf("moved back: %+v", p)
	}
}

func TestMoveOpenedFolderAndSubpages(t *testing.T) {
	e := newTestEnv(t)
	dir := e.openFolder(map[string]string{
		"page.markdown":     "# 页\n",
		"page/sub.md":       "# 子\n\n[页](../page.markdown)\n",
		"server.md":         "# 服务\n",
		"server/main.go":    "package main",
		"deep/in/leaf.md":   "# 叶\n",
		"deep/in/.env":      "x",
		"odd #name/file.md": "# 怪\n",
	})
	other := e.openFolder(map[string]string{"x.md": "# 别\n"})
	items := e.items()
	move := func(title string) string { return "/api/posts/" + items[title].ID + "/move" }

	// A folder that has no articles is not one of subpages.
	e.must(200, "POST", move("服务"), map[string]string{"dir": other})
	if !isThere(other, "server.md") || !isThere(dir, "server/main.go") {
		t.Error("the program beside server.md went along, or server.md did not")
	}

	// Under a page that has none yet, in the other opened folder.
	e.must(200, "POST", move("页"), map[string]string{"dir": filepath.Join(other, "x")})
	if got := e.items()["子"].Path; got != filepath.Join(other, "x", "page", "sub.md") || !isThere(other, "x", "page.markdown") {
		t.Errorf("subpage at %s", got)
	}
	if got := readFile(t, other, "x", "page", "sub.md"); !strings.Contains(got, "(../page.markdown)") {
		t.Errorf("link that still works was changed: %q", got)
	}

	// Folders, their names being whatever they are.
	e.must(201, "POST", "/api/folders", map[string]string{"parent": dir, "name": "空"})
	if got := decode[[]string](t, e.do("GET", "/api/folders", nil, nil)); !slices.Contains(got, filepath.ToSlash(filepath.Join(dir, "空"))) {
		t.Errorf("empty folders: %v", got)
	}
	for _, name := range []string{"deep", "odd #name"} {
		e.must(200, "POST", "/api/folders/move", map[string]string{"path": filepath.Join(dir, name), "parent": filepath.Join(dir, "空"), "name": name})
	}
	if got := e.items()["叶"].Path; got != filepath.Join(dir, "空", "deep", "in", "leaf.md") || !isThere(dir, "空/deep/in/.env") {
		t.Errorf("leaf at %s", got)
	}

	// The order made by hand is kept, and the opened folder left as it is.
	e.must(204, "PUT", "/api/order", map[string]any{"dir": filepath.ToSlash(filepath.Join(dir, "空")), "names": []string{"odd #name", "deep"}})
	e.must(200, "POST", "/api/folders/move", map[string]string{"path": filepath.Join(dir, "空"), "parent": dir, "name": "满"})
	if got := e.order()[filepath.ToSlash(filepath.Join(dir, "满"))]; !slices.Equal(got, []string{"odd #name", "deep"}) {
		t.Errorf("order: %v", e.order())
	}
	if len(e.list()) != 6 {
		t.Errorf("%d articles", len(e.list()))
	}
}

func TestMoveOpenedRefusals(t *testing.T) {
	e := newTestEnv(t)
	e.write("posts/p.md", "# 文\n")
	e.sync()
	dir := e.openFolder(map[string]string{"a.md": "# 甲\n", "sub/b.md": "# 乙\n", ".git/c": "c"})
	away, _ := filepath.EvalSymlinks(t.TempDir())
	if err := os.WriteFile(filepath.Join(away, "real.md"), []byte("# 链\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(away, "real.md"), filepath.Join(dir, "link.md")); err != nil {
		t.Skip(err)
	}
	if err := os.Symlink(away, filepath.Join(dir, "out")); err != nil {
		t.Fatal(err)
	}
	e.sync()
	items := e.items()
	for _, to := range []string{away, filepath.Join(dir, "out"), filepath.Join(dir, ".git"), filepath.Join(dir, "nowhere"),
		filepath.Join(dir, "a.md"), dir + "/../" + filepath.Base(away), "posts"} {
		e.refused("POST", "/api/posts/"+items["甲"].ID+"/move", map[string]string{"dir": to})
	}
	e.refused("POST", "/api/posts/"+items["甲"].ID+"/move", map[string]string{"name": "../x"})
	e.refused("POST", "/api/posts/"+items["文"].ID+"/move", map[string]string{"dir": dir})
	e.refused("POST", "/api/posts/"+items["链"].ID+"/move", map[string]string{"dir": filepath.Join(dir, "sub")})
	e.refused("POST", "/api/folders/move", map[string]string{"path": dir, "parent": dir, "name": "x"})
	e.refused("POST", "/api/folders/move", map[string]string{"path": filepath.Join(dir, "sub"), "parent": "posts", "name": "sub"})
	e.refused("POST", "/api/folders/move", map[string]string{"path": away, "parent": dir, "name": "x"})
	e.refused("DELETE", "/api/folders", map[string]string{"path": dir})
	e.refused("DELETE", "/api/folders", map[string]string{"path": filepath.Join(dir, "out")})
	e.refused("DELETE", "/api/folders", map[string]string{"path": away})
	e.refused("DELETE", "/api/posts/"+items["链"].ID+"?purge=1", nil)
	e.refused("POST", "/api/folders", map[string]string{"parent": away, "name": "x"})
	if !isThere(dir, "a.md") || !isThere(dir, "sub/b.md") || !isThere(dir, "link.md") || !e.has("posts/p.md") {
		t.Error("a refused move moved something")
	}
}

func TestMoveFileOpenedByItself(t *testing.T) {
	e := newTestEnv(t)
	dir := e.openFolder(map[string]string{"x.md": "# 别\n"})
	loose, _ := filepath.EvalSymlinks(t.TempDir())
	for name, body := range map[string]string{"a.md": "# 甲\n", "a/hidden.md": "# 未打开\n", "t.txt": "# 文本\n"} {
		path := filepath.Join(loose, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e.open(filepath.Join(loose, "a.md"))
	e.open(filepath.Join(loose, "t.txt"))

	e.must(200, "POST", "/api/posts/"+e.items()["甲"].ID+"/move", map[string]string{"name": "新名"})
	if got := e.items()["甲"].Path; got != filepath.Join(loose, "新名.md") {
		t.Errorf("renamed to %s", got)
	}
	for _, title := range []string{"甲", "文本"} {
		e.must(200, "POST", "/api/posts/"+e.items()[title].ID+"/move", map[string]string{"dir": dir})
	}
	if !isThere(loose, "a/hidden.md") {
		t.Error("a folder that was not opened went along")
	}
	// In the folder now; a .txt there is listed only for being opened itself.
	want := []workspace.Opened{{Path: dir, Dir: true}, {Path: filepath.Join(dir, "t.txt")}}
	if got := e.ws.Opened(); !slices.Equal(got, want) {
		t.Errorf("opened: %v", got)
	}
	e.sync()
	if len(e.list()) != 3 {
		t.Errorf("listed: %+v", e.list())
	}
}
