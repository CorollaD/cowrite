package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func realTemp(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// Everything around the body of a file cowrite does not own survives a save.
func TestOutsideFileKeepsItsForm(t *testing.T) {
	w, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ in, body, out, title string }{
		"plain":       {"# 标题\n\n旧", "# 标题\n\n旧", "新", "标题"},
		"front":       {"---\ntags: a, b\ntitle:   'x'\n# note\n---\n\n旧\n", "旧\n", "---\ntags: a, b\ntitle:   'x'\n# note\n---\n\n新", "旧"},
		"crlf":        {"---\r\ntitle: x\r\n---\r\na\r\nb\r\n", "a\nb\n", "---\r\ntitle: x\r\n---\r\n新", "x"},
		"bom":         {"\ufeff旧", "旧", "\ufeff新", "旧"},
		"rule":        {"---\n不是 front matter\n", "---\n不是 front matter\n", "新", "---"},
		"cowrite's":   {"---\nid: abc\ntitle: x\n---\n\n旧", "旧", "---\nid: abc\ntitle: x\n---\n\n新", "x"},
		"empty front": {"---\n---\n旧", "旧", "---\n---\n新", "旧"},
	} {
		t.Run(name, func(t *testing.T) {
			path := write(t, filepath.Join(realTemp(t), "f.md"), c.in)
			if err := os.Chmod(path, 0o600); err != nil {
				t.Fatal(err)
			}
			e, err := w.Load(path)
			if err != nil {
				t.Fatal(err)
			}
			if e.Post.Body != c.body || e.Post.Meta.Title != c.title {
				t.Errorf("body %q title %q", e.Post.Body, e.Post.Meta.Title)
			}
			if e.Post.Meta.ID == "" || e.Post.Meta.ID == "abc" {
				t.Errorf("id = %q", e.Post.Meta.ID)
			}
			if same, _ := e.Post.Bytes(); string(same) != c.in {
				t.Errorf("unedited = %q, want %q", same, c.in)
			}
			e.Post.Body = "新"
			e.Post.Meta.Title = "ignored"
			if _, err := w.Save(path, e.Post, e.Hash); err != nil {
				t.Fatal(err)
			}
			got, _ := os.ReadFile(path)
			if string(got) != c.out {
				t.Errorf("saved %q, want %q", got, c.out)
			}
			if info, _ := os.Stat(path); runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
				t.Errorf("mode = %v", info.Mode())
			}
			if _, err := w.Save(path, e.Post, e.Hash); !errors.Is(err, ErrConflict) {
				t.Errorf("stale save: %v", err)
			}
		})
	}
	if _, err := w.Load(write(t, filepath.Join(realTemp(t), "gbk.md"), "\xd6\xd0\xce\xc4")); !errors.Is(err, ErrCannotOpen) {
		t.Errorf("non-UTF-8: %v", err)
	}
}

func TestResolve(t *testing.T) {
	root := realTemp(t)
	w, err := New(filepath.Join(root, "ws"))
	if err != nil {
		t.Fatal(err)
	}
	post := write(t, filepath.Join(w.PostsDir(), "a.md"), "x")
	if o, err := w.Resolve(post); err != nil || o.Path != post {
		t.Errorf("a post = %+v, %v", o, err)
	}
	for _, bad := range []string{
		root, w.Root, w.PostsDir(), w.MetaDir(), filepath.Join(root, "none.md"),
		write(t, filepath.Join(root, "a.png"), "x"),
	} {
		if _, err := w.Resolve(bad); !errors.Is(err, ErrCannotOpen) {
			t.Errorf("Resolve(%s) = %v", bad, err)
		}
	}
}

func TestScanCoversOpenedFolder(t *testing.T) {
	dir := realTemp(t)
	w, _ := New(t.TempDir())
	for _, f := range []string{"a.md", "sub/b.markdown", "c.txt", ".git/d.md", "node_modules/e.md", "sub/.f.md"} {
		write(t, filepath.Join(dir, f), "x")
	}
	o, err := w.Resolve(dir)
	if err != nil {
		t.Fatal(err)
	}
	w.SetOpened([]Opened{o, {Path: filepath.Join(dir, "gone"), Dir: true}})
	entries, err := w.Scan(nil)
	if err != nil || len(entries) != 2 {
		t.Fatalf("%d entries, %v", len(entries), err)
	}
	for f, want := range map[string]bool{"a.md": true, "sub/b.markdown": true, "c.txt": false, ".git/d.md": false} {
		if got := w.Includes(filepath.Join(dir, f)); got != want {
			t.Errorf("Includes(%s) = %v", f, got)
		}
	}
}

func TestImport(t *testing.T) {
	w, _ := New(t.TempDir())
	when := time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC)
	run := func(name string, files ...[2]string) (*Import, []*Entry, int) {
		t.Helper()
		im, err := w.NewImport(name)
		if err != nil {
			t.Fatal(err)
		}
		defer im.Discard()
		for _, f := range files {
			if err := im.Add(f[0], when, strings.NewReader(f[1])); err != nil {
				t.Fatal(err)
			}
		}
		entries, missing, err := im.Finish()
		if err != nil {
			t.Fatal(err)
		}
		return im, entries, missing
	}

	files := [][2]string{
		{"a.md", "---\nid: old\ntitle: 甲\nlang: zh\n---\n![](img/x%20y.png) ![](../up.png) ![](https://e.com/z.png)"},
		{"img/x y.png", "png"},
		{"sub/b.md", "---\ntags: 随笔, 旅行\ndate: 2021\n---\n# 乙\n"},
		{"sub/b.txt", "\xd6\xd0\xce\xc4"},
		{"../evil.md", "x"}, {".git/config.md", "x"}, {"run.sh", "x"}, {"bin.txt", "a\x00b"},
	}
	im, entries, missing := run("笔记", files...)
	if len(entries) != 3 || im.Images != 1 || missing != 1 || len(im.Skipped) != 4 {
		t.Fatalf("%d entries, %d images, %d missing, skipped %v", len(entries), im.Images, missing, im.Skipped)
	}
	a, b, c := entries[0], entries[1], entries[2]
	if a.Post.Meta.ID == "old" || a.Post.Meta.Title != "甲" || a.Post.Meta.Extra["lang"] != "zh" || !a.Post.Meta.Updated.Equal(when) {
		t.Errorf("a = %+v", a.Post.Meta)
	}
	if b.Post.Meta.Title != "乙" || len(b.Post.Meta.Tags) != 2 || b.Post.Meta.Extra["date"] == nil {
		t.Errorf("b = %+v", b.Post.Meta)
	}
	if c.Post.Body != "中文" || filepath.Base(c.Path) != "b-2.md" {
		t.Errorf("c = %s %q", c.Path, c.Post.Body)
	}
	if _, err := os.Stat(filepath.Join(w.PostsDir(), "笔记", "img", "x y.png")); err != nil {
		t.Error(err)
	}
	if _, again, _ := run("笔记", files[0]); filepath.Base(filepath.Dir(again[0].Path)) != "笔记-2" {
		t.Errorf("second import went to %s", again[0].Path)
	}
	if _, loose, _ := run("", [2]string{"x.txt", "一行"}, [2]string{"空.md", ""}); len(loose) != 2 || loose[1].Post.Meta.Title != "空" {
		t.Errorf("loose = %+v", loose)
	}
	if _, none, _ := run("只有图", [2]string{"a.png", "png"}); none != nil {
		t.Error("imported a folder without posts")
	}
	left, _ := filepath.Glob(filepath.Join(w.MetaDir(), "import-*"))
	if len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
	for in, want := range map[string]string{"..": "导入", "a/b": "a-b", "": "导入", ".x": "x"} {
		if got := folderName(in); got != want {
			t.Errorf("folderName(%q) = %q", in, got)
		}
	}
}

// A folder beside a page of the same name holds that page's subpages.
func TestImportStaysOutOfPages(t *testing.T) {
	w, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.PostsDir(), "旅行.md"), []byte("# 旅行\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	im, err := w.NewImport("旅行")
	if err != nil {
		t.Fatal(err)
	}
	defer im.Discard()
	if err := im.Add("a.md", time.Now(), strings.NewReader("# 甲\n")); err != nil {
		t.Fatal(err)
	}
	entries, _, err := im.Finish()
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries = %v, %v", entries, err)
	}
	if got := filepath.Base(filepath.Dir(entries[0].Path)); got != "旅行-2" {
		t.Errorf("imported into %q", got)
	}
}

func TestMoveLeavesImageOthersShow(t *testing.T) {
	w, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const name = "我 图.png"
	write := func(path, text string) string {
		path = filepath.Join(w.PostsDir(), filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	img := write("images/"+name, "x")
	link := "![](" + LinkDest("images/"+name) + ")\n"
	a := write("a.md", link)
	write("b.md", link)
	write("to/c.md", "")
	if _, err := w.MovePost(a, filepath.Join(w.PostsDir(), "to"), "a", []string{filepath.Join("images", name)}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(img); err != nil {
		t.Errorf("the image b.md shows is gone: %v", err)
	}
}

// A page put back beside a folder that has its name by now would take that
// folder for its subpages.
func TestRestoreLeavesFoldersAlone(t *testing.T) {
	ws, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	page := filepath.Join(ws.PostsDir(), "旅行.md")
	if err := os.WriteFile(page, []byte("# 旅行\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	trashed, err := ws.Trash(page, "旅行")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(ws.PostsDir(), "旅行"), 0o755); err != nil {
		t.Fatal(err)
	}
	to, err := ws.Restore(trashed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if exists(SubpagesDir(to)) {
		t.Errorf("%s took over the folder beside it", to)
	}
}
