package workspace

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
)

// ErrInvalid marks errors about what the user asked for, whose text is
// meant for them.
var ErrInvalid = errors.New("invalid request")

// userError is an error whose whole text is for the user.
type userError struct{ msg string }

func (e *userError) Error() string { return e.msg }
func (e *userError) Unwrap() error { return ErrInvalid }

// Invalid makes an error to show the user as it is.
func Invalid(format string, a ...any) error { return &userError{fmt.Sprintf(format, a...)} }

// Folder resolves a directory named by its index key, such as
// "posts/2026/12". Only the posts tree can be named this way.
func (w *Workspace) Folder(key string) (string, error) {
	rel := filepath.FromSlash(key)
	path := filepath.Join(w.Root, rel)
	if !filepath.IsLocal(rel) || !within(w.PostsDir(), path) {
		return "", Invalid("只能整理文章目录里的文件夹")
	}
	inner, err := filepath.Rel(w.PostsDir(), path)
	if err != nil {
		return "", err
	}
	if inner != "." {
		at := w.PostsDir()
		for _, part := range strings.Split(inner, string(filepath.Separator)) {
			if skipDir(part) {
				return "", Invalid("不能使用文件夹「%s」", part)
			}
			at = filepath.Join(at, part)
			// A link could lead out of the posts tree.
			if info, err := os.Lstat(at); err == nil && !info.IsDir() {
				return "", Invalid("「%s」不是文件夹", part)
			}
		}
	}
	return path, nil
}

// Dir resolves a directory articles may be put in: one in the posts tree,
// or in a folder the user has opened.
func (w *Workspace) Dir(key string) (string, error) {
	if !IsOutside(key) {
		return w.Folder(key)
	}
	dir := filepath.Clean(key)
	if w.openedRoot(dir) == "" {
		return "", Invalid("这个文件夹没有打开")
	}
	there := dir
	if !exists(dir) && (exists(dir+".md") || exists(dir+".markdown")) {
		there = filepath.Dir(dir) // for the first page under that one
	}
	// A link could lead out of the opened folder.
	real, err := filepath.EvalSymlinks(there)
	if err != nil || real != there {
		return "", Invalid("找不到文件夹 %s", key)
	}
	if info, err := os.Stat(there); err != nil || !info.IsDir() {
		return "", Invalid("「%s」不是文件夹", filepath.Base(there))
	}
	return dir, nil
}

// sameSide refuses a move between the posts tree and an opened folder. The
// files of the two are kept differently: a post carries its ID and more in
// its front matter, an opened file is left as other tools made it.
func (w *Workspace) sameSide(from, dir string) error {
	if IsOutside(w.Key(from)) != IsOutside(w.Key(dir)) {
		return Invalid("「我的文章」和打开的文件夹之间不能直接移动")
	}
	return nil
}

// freePath returns dir/base+ext, numbered if that name is taken.
func freePath(dir, base, ext string) string {
	path := filepath.Join(dir, base+ext)
	for i := 2; exists(path); i++ {
		path = filepath.Join(dir, fmt.Sprintf("%s-%d%s", base, i, ext))
	}
	return path
}

// freePage is freePath for a new page. A folder of that name counts as
// taking it: what is in there would become the pages under the new one.
func freePage(dir, base string) string {
	path := filepath.Join(dir, base+".md")
	for i := 2; exists(path) || exists(SubpagesDir(path)); i++ {
		path = filepath.Join(dir, fmt.Sprintf("%s-%d.md", base, i))
	}
	return path
}

// besidePage refuses to put a folder where it would become the pages under
// a page that is there already.
func besidePage(folder string) error {
	if exists(folder+".md") || exists(folder+".markdown") {
		return Invalid("已经有叫「%s」的页面", filepath.Base(folder))
	}
	return nil
}

// CreateIn writes a new article into a directory from Dir. Outside
// the posts tree the file is the body alone, as for any opened file.
func (w *Workspace) CreateIn(dir string, post *Post) (*Entry, error) {
	path := freePage(dir, Slugify(post.Meta.Title))
	if !IsOutside(w.Key(path)) {
		return w.Save(path, post, "")
	}
	data := []byte(post.Body)
	w.markSelfWritten(path, HashContent(data))
	if err := WriteAtomic(path, data, 0o644); err != nil {
		return nil, err
	}
	return w.Load(path)
}

// CleanName checks a file or folder name the user typed.
func CleanName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." || skipDir(name) ||
		unsafeName.MatchString(name) || strings.HasSuffix(name, ".") || len(name) > 200 {
		return "", Invalid("这个名字不能用，不要包含 / \\ : * ? \" < > | ，也不要以点开头或结尾")
	}
	return name, nil
}

// MakeFolder creates a folder inside another.
func (w *Workspace) MakeFolder(parentKey, name string) (string, error) {
	parent, err := w.Dir(parentKey)
	if err != nil {
		return "", err
	}
	if name, err = CleanName(name); err != nil {
		return "", err
	}
	path := filepath.Join(parent, name)
	if err := besidePage(path); err != nil {
		return "", err
	}
	if err := os.MkdirAll(parent, 0o755); err != nil { // a page's may not be there yet
		return "", fmt.Errorf("create folder: %w", err)
	}
	if err := os.Mkdir(path, 0o755); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return "", Invalid("「%s」已经存在", name)
		}
		return "", fmt.Errorf("create folder: %w", err)
	}
	return filepath.ToSlash(w.Key(path)), nil
}

const finderFile = ".DS_Store"

// This is asked for with every look at the list, and an opened folder may
// have a lot in it besides articles.
const maxEmptyScan = 10000

// ignorable reports whether a file does not count as something in a folder.
func (w *Workspace) ignorable(path string) bool {
	name := filepath.Base(path)
	return name == finderFile || name == databaseFile && !IsOutside(w.Key(path))
}

// EmptyFolders lists the folders in the posts tree and in opened folders
// that hold no files at any depth, which the index, knowing only articles,
// cannot tell of.
func (w *Workspace) EmptyFolders() []string {
	out := []string{}
	var root string
	left := 0
	var visit func(dir string) bool
	visit = func(dir string) bool {
		entries, err := os.ReadDir(dir)
		if left -= len(entries); err != nil || root != w.PostsDir() && left < 0 {
			return false
		}
		mark, empty := len(out), true
		if dir != root {
			out = append(out, filepath.ToSlash(w.Key(dir)))
		}
		for _, e := range entries {
			path := filepath.Join(dir, e.Name())
			switch {
			case e.IsDir() && !skipDir(e.Name()):
				empty = visit(path) && empty
			case !w.ignorable(path):
				empty = false
			}
		}
		if !empty && dir != root {
			out = append(out[:mark], out[mark+1:]...)
		}
		return empty
	}
	root = w.PostsDir()
	visit(root)
	for _, o := range w.Opened() {
		if o.Dir && w.openedRoot(o.Path) == o.Path { // others are seen with the one they are in
			root, left = o.Path, maxEmptyScan
			visit(root)
		}
	}
	return out
}

// isRoot reports whether a directory is one of those the tree starts from.
func (w *Workspace) isRoot(dir string) bool {
	return dir == w.PostsDir() ||
		slices.ContainsFunc(w.Opened(), func(o Opened) bool { return o.Path == dir })
}

// RemoveFolder deletes a folder that holds no files.
func (w *Workspace) RemoveFolder(key string) error {
	path, err := w.Dir(key)
	if err != nil {
		return err
	}
	if w.isRoot(path) {
		return Invalid("不能删除最上层的目录")
	}
	var dirs, junk []string
	err = filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir():
			dirs = append(dirs, p)
		case w.ignorable(p):
			junk = append(junk, p)
		default:
			return Invalid("文件夹里还有文件，先移走或删除它们")
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, p := range junk {
		_ = os.Remove(p)
	}
	for i := len(dirs) - 1; i >= 0; i-- { // innermost first
		if err := os.Remove(dirs[i]); err != nil {
			return fmt.Errorf("remove folder: %w", err)
		}
	}
	return nil
}

// MoveFolder renames a folder or puts it into another one, with all that
// is in it. It returns the new key.
func (w *Workspace) MoveFolder(key, parentKey, name string) (string, error) {
	from, err := w.Dir(key)
	if err != nil {
		return "", err
	}
	parent, err := w.Dir(parentKey)
	if err != nil {
		return "", err
	}
	if err := w.sameSide(from, parent); err != nil {
		return "", err
	}
	if name != filepath.Base(from) { // the name it has is good enough to keep
		if name, err = CleanName(name); err != nil {
			return "", err
		}
	}
	if w.isRoot(from) {
		return "", Invalid("不能移动最上层的目录")
	}
	if within(from, parent) {
		return "", Invalid("不能把文件夹移动到它自己里面")
	}
	if info, err := os.Stat(from); err != nil || !info.IsDir() {
		return "", Invalid("找不到这个文件夹")
	}
	to := filepath.Join(parent, name)
	if to == from {
		return key, nil
	}
	if err := besidePage(to); err != nil {
		return "", err
	}
	if err := w.imagesUsedAbove(from); err != nil {
		return "", err
	}
	if exists(to) && !sameFile(from, to) { // the same one when only letter case changes
		return "", Invalid("目标位置已经有「%s」", name)
	}
	if err := w.renameDir(from, to); err != nil {
		return "", err
	}
	return filepath.ToSlash(w.Key(to)), nil
}

// renameDir moves a directory with all that is in it.
func (w *Workspace) renameDir(from, to string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return fmt.Errorf("move folder: %w", err)
	}
	// So that the watcher does not report the articles as edited elsewhere.
	_ = filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !isMarkdown(p) {
			return nil
		}
		if data, err := os.ReadFile(p); err == nil {
			if rel, err := filepath.Rel(from, p); err == nil {
				w.markSelfWritten(filepath.Join(to, rel), HashContent(data))
			}
		}
		return nil
	})
	if err := os.Rename(from, to); err != nil {
		return renameError("move folder", err)
	}
	return nil
}

// renameError says so when the reason is that opened folders are on
// different disks, which a rename cannot cross.
func renameError(what string, err error) error {
	const notSameDevice = syscall.Errno(17) // as Windows numbers it
	if errors.Is(err, syscall.EXDEV) || runtime.GOOS == "windows" && errors.Is(err, notSameDevice) {
		return Invalid("两个文件夹不在同一个磁盘上，不能直接移动")
	}
	return fmt.Errorf("%s: %w", what, err)
}

func sameFile(a, b string) bool {
	x, err := os.Stat(a)
	if err != nil {
		return false
	}
	y, err := os.Stat(b)
	return err == nil && os.SameFile(x, y)
}

// imagesUsedAbove refuses to move a folder holding images that articles
// above it, other than except, show: their links would break.
func (w *Workspace) imagesUsedAbove(folder string, except ...string) error {
	root := w.PostsDir()
	if !within(root, folder) {
		root = w.openedRoot(filepath.Dir(folder))
	}
	for dir := filepath.Dir(folder); root != "" && within(root, dir); dir = filepath.Dir(dir) {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if e.IsDir() || !isMarkdown(e.Name()) {
				continue
			}
			path := filepath.Join(dir, e.Name())
			if slices.Contains(except, path) {
				continue
			}
			post, err := w.Load(path)
			if err != nil {
				continue
			}
			for _, src := range append(localImages(post.Post.Body), post.Post.Meta.Cover) {
				if img := filepath.Join(dir, src); src != "" && within(folder, img) && exists(img) {
					return Invalid("「%s」用到了这个文件夹里的图片，移动后会显示不出来", e.Name())
				}
			}
		}
	}
	return nil
}

// pageName is the name to give a page's file, without its extension. One
// typed by the user is checked; the one it has is good enough to keep.
func pageName(page, name string) (string, error) {
	name = strings.TrimSuffix(name, filepath.Ext(page))
	if name == filepath.Base(SubpagesDir(page)) {
		return name, nil
	}
	return CleanName(name)
}

// MovePost puts an article into another folder, under the given file name,
// together with the images it shows. images are their paths relative to the
// article. Its content stays as it is.
//
// From an opened folder the images are copied, and the originals stay:
// something else there that we know nothing of may use them.
func (w *Workspace) MovePost(from, dir, name string, images []string) (string, error) {
	if err := w.sameSide(from, dir); err != nil {
		return "", err
	}
	outside, ext := IsOutside(w.Key(from)), filepath.Ext(from)
	name, err := pageName(from, name)
	if err != nil {
		return "", err
	}
	if info, err := os.Lstat(from); err == nil && !info.Mode().IsRegular() {
		return "", Invalid("「%s」是指向别处的链接，不能在这里移动", filepath.Base(from))
	}
	oldDir := filepath.Dir(from)
	to := filepath.Join(dir, name+ext)
	if to == from {
		return from, nil
	}
	if exists(to) && !sameFile(from, to) {
		if dir == oldDir {
			return "", Invalid("已经有叫「%s」的文件", name)
		}
		to = freePath(dir, name, ext)
	}
	data, err := os.ReadFile(from)
	if err != nil {
		return "", fmt.Errorf("read post: %w", err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("move post: %w", err)
	}

	// Images are copied first and the originals removed last, so whatever
	// fails, the article has its images.
	type copied struct {
		from, to string
		data     []byte
	}
	var moved []copied
	if dir != oldDir {
		seen := map[string]bool{}
		for _, rel := range images {
			src := filepath.Join(oldDir, rel)
			if seen[src] || !within(oldDir, src) {
				continue
			}
			seen[src] = true
			info, err := os.Lstat(src)
			if err != nil || !info.Mode().IsRegular() {
				continue // was not showing before either
			}
			img, err := os.ReadFile(src)
			if err != nil {
				return "", fmt.Errorf("read image: %w", err)
			}
			dst := filepath.Join(dir, rel)
			if there, err := os.ReadFile(dst); err == nil && !bytes.Equal(there, img) {
				return "", Invalid("目标文件夹里有同名但内容不同的图片「%s」，先改个名字再移动", filepath.ToSlash(rel))
			}
			moved = append(moved, copied{src, dst, img})
		}
		for _, c := range moved {
			if exists(c.to) {
				continue
			}
			if err := WriteAtomic(c.to, c.data, 0o644); err != nil {
				return "", fmt.Errorf("copy image: %w", err)
			}
		}
	}
	w.markSelfWritten(to, HashContent(data))
	if err := os.Rename(from, to); err != nil {
		return "", renameError("move post", err)
	}
	for _, c := range moved {
		if outside || c.from == c.to || w.mentioned(filepath.Base(c.from)) {
			continue
		}
		if os.Remove(c.from) == nil {
			if d := filepath.Dir(c.from); d != oldDir {
				_ = os.Remove(d) // only goes if nothing else is in it
			}
		}
	}
	return to, nil
}

// mentioned reports whether any article or anything in the trash, other
// than those beside a new copy, might show an image of this name. It errs
// on the side of yes: a spare copy does no harm, a missing image does.
func (w *Workspace) mentioned(name string) bool {
	found := errors.New("found")
	escaped := url.PathEscape(name)
	count := 0
	for _, root := range []string{w.PostsDir(), w.trashDir()} {
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".md") {
				return nil
			}
			data, err := os.ReadFile(p)
			if err != nil || bytes.Contains(data, []byte(name)) || bytes.Contains(data, []byte(escaped)) {
				count++ // the moved article itself is one
			}
			if count > 1 {
				return found
			}
			return nil
		})
	}
	return count > 1
}

// LocalImages lists the images an article refers to by path, relative to it.
func (p *Post) LocalImages() []string {
	out := localImages(p.Body)
	if p.Meta.Cover != "" {
		out = append(out, filepath.FromSlash(p.Meta.Cover))
	}
	return out
}

const summaryField = "summary"

// Summary is the article's description, used when publishing.
func (p *Post) Summary() string {
	s, _ := p.Meta.Extra[summaryField].(string)
	return s
}

func (p *Post) SetSummary(s string) {
	if s == "" {
		delete(p.Meta.Extra, summaryField)
		return
	}
	if p.Meta.Extra == nil {
		p.Meta.Extra = map[string]any{}
	}
	p.Meta.Extra[summaryField] = s
}
