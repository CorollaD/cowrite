package workspace

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Opened is a file or folder outside the posts tree that the user opened to
// edit where it is. Such a file belongs to the user's other tools as well:
// cowrite changes its body and nothing else.
type Opened struct {
	Path string `json:"path"` // absolute, symlinks resolved
	Dir  bool   `json:"dir"`
}

const (
	maxOpenedFile = 5 << 20
	// A folder is walked and watched whole, so one such as the home
	// directory has to be turned down.
	maxOpenedPosts   = 3000
	maxOpenedEntries = 50000
)

// ErrCannotOpen marks errors whose text is meant for the user.
var ErrCannotOpen = errors.New("cannot open")

func cannotOpen(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrCannotOpen, fmt.Sprintf(format, a...))
}

// IsText reports whether a file name is one that can be opened as a post.
func IsText(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".md", ".markdown", ".txt":
		return !strings.HasPrefix(filepath.Base(name), ".")
	}
	return false
}

// In a folder, .txt is more often a licence or a log than writing.
func isMarkdown(name string) bool {
	return IsText(name) && !strings.EqualFold(filepath.Ext(name), ".txt")
}

func skipDir(name string) bool {
	return strings.HasPrefix(name, ".") || name == "node_modules"
}

func within(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && filepath.IsLocal(rel)
}

// Key is how the index refers to a file: relative to the workspace for a
// post, absolute for a file opened from elsewhere.
func (w *Workspace) Key(path string) string {
	if within(w.PostsDir(), path) {
		if rel, err := filepath.Rel(w.Root, path); err == nil {
			return rel
		}
	}
	return path
}

// Abs is the reverse of Key.
func (w *Workspace) Abs(key string) string {
	if IsOutside(key) {
		return key
	}
	return filepath.Join(w.Root, key)
}

// IsOutside reports whether an index key names a file opened from outside
// the workspace.
func IsOutside(key string) bool { return filepath.IsAbs(key) }

// OpenedChanged receives after the set of opened files changes.
func (w *Workspace) OpenedChanged() <-chan struct{} { return w.openedChanged }

func (w *Workspace) Opened() []Opened {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.opened)
}

func (w *Workspace) SetOpened(list []Opened) {
	w.mu.Lock()
	same := slices.Equal(w.opened, list)
	w.opened = slices.Clone(list)
	w.mu.Unlock()
	if same {
		return
	}
	select {
	case w.openedChanged <- struct{}{}:
	default:
	}
}

// Includes reports whether a path is a post, or a file the user opened
// either itself or with its folder.
func (w *Workspace) Includes(path string) bool {
	if within(w.PostsDir(), path) {
		base := filepath.Base(path)
		return strings.HasSuffix(base, ".md") && !strings.HasPrefix(base, ".")
	}
	for _, o := range w.Opened() {
		if o.Path == path || o.Dir && isMarkdown(path) && o.reaches(filepath.Dir(path)) {
			return true
		}
	}
	return false
}

// Watches reports whether a directory is part of the posts tree or of an
// opened folder.
func (w *Workspace) Watches(dir string) bool {
	return within(w.PostsDir(), dir) ||
		slices.ContainsFunc(w.Opened(), func(o Opened) bool { return o.Dir && o.reaches(dir) })
}

func (o Opened) reaches(dir string) bool {
	rel, err := filepath.Rel(o.Path, dir)
	if err != nil || !filepath.IsLocal(rel) {
		return false
	}
	return rel == "." || !slices.ContainsFunc(strings.Split(rel, string(filepath.Separator)), skipDir)
}

// openedRoot is the outermost opened folder a directory is in, or "".
func (w *Workspace) openedRoot(dir string) string {
	root := ""
	for _, o := range w.Opened() {
		if o.Dir && o.reaches(dir) && (root == "" || len(o.Path) < len(root)) {
			root = o.Path
		}
	}
	return root
}

// MoveOpened brings a list of opened files and folders in line with moves.
// A file now in an opened folder is there with it, and needs no entry.
func MoveOpened(list []Opened, moves []Moved) []Opened {
	var out []Opened
	for _, o := range list {
		to := moveTo(o.Path, moves, false)
		inFolder := func(f Opened) bool {
			return f.Dir && f.reaches(filepath.Dir(to)) && isMarkdown(to)
		}
		if !o.Dir && to != o.Path && slices.ContainsFunc(list, inFolder) {
			continue
		}
		o.Path = to
		out = append(out, o)
	}
	return out
}

// Resolve checks that the user may open path in place, and returns it in
// the form it is remembered by. A path in the posts tree comes back as the
// post it is.
func (w *Workspace) Resolve(path string) (Opened, error) {
	abs, err := filepath.Abs(path)
	if err == nil {
		abs, err = filepath.EvalSymlinks(abs)
	}
	if err != nil {
		return Opened{}, cannotOpen("找不到 %s", path)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return Opened{}, cannotOpen("读不了 %s", path)
	}
	posts, root := w.PostsDir(), w.Root
	if p, err := filepath.EvalSymlinks(posts); err == nil {
		posts = p
	}
	if p, err := filepath.EvalSymlinks(root); err == nil {
		root = p
	}

	o := Opened{Path: abs, Dir: info.IsDir()}
	if !o.Dir {
		if !info.Mode().IsRegular() || !IsText(abs) {
			return Opened{}, cannotOpen("只能打开 .md、.markdown 和 .txt 文件")
		}
		if rel, err := filepath.Rel(posts, abs); err == nil && filepath.IsLocal(rel) {
			o.Path = filepath.Join(w.PostsDir(), rel)
			if !w.Includes(o.Path) {
				return Opened{}, cannotOpen("文章目录里只支持 .md 文件")
			}
		}
		return o, nil
	}
	if within(abs, posts) || within(posts, abs) || within(filepath.Join(root, ".cowrite"), abs) {
		return Opened{}, cannotOpen("这个文件夹和当前的文章目录重叠，里面的文章已经在列表里，或者需要用「更换文章目录」")
	}
	n, seen := 0, 0
	err = o.walk(func(string, fs.DirEntry) error {
		n++
		return nil
	}, func() error {
		if seen++; seen > maxOpenedEntries || n > maxOpenedPosts {
			return cannotOpen("这个文件夹里的文件太多了，选小一点的范围（最多 %d 篇文章）", maxOpenedPosts)
		}
		return nil
	})
	if err != nil {
		return Opened{}, err
	}
	return o, nil
}

// walk visits the files an opened path covers. Parts that cannot be read
// are passed over. step, if given, is called for everything met on the way.
func (o Opened) walk(visit func(path string, d fs.DirEntry) error, step func() error) error {
	return filepath.WalkDir(o.Path, func(path string, d fs.DirEntry, err error) error {
		if step != nil {
			if err := step(); err != nil {
				return err
			}
		}
		if d == nil {
			return nil // the opened path itself is gone, perhaps on a drive not connected
		}
		if d.IsDir() {
			if err != nil || path != o.Path && skipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if err != nil || path != o.Path && !isMarkdown(path) {
			return nil
		}
		return visit(path, d)
	})
}

// OutsideID gives a file opened from elsewhere a stable identity without
// writing one into it. An ID already in the file is not used: it may be a
// copy of a post, which has that ID too. Going by the path, it changes when
// the file is moved.
func OutsideID(path string) string {
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte("cowrite-file:"+filepath.ToSlash(path))).String()
}

// parseOutside reads a file cowrite does not own. Everything but the body
// is kept to be written back exactly.
func parseOutside(path string, data []byte, info fs.FileInfo) (*Post, error) {
	if !utf8.Valid(data) {
		return nil, cannotOpen("%s 不是 UTF-8 编码，直接编辑会损坏内容。可以用「导入文件」转换成新文章", filepath.Base(path))
	}
	head, body := splitOutside(data)
	keep := &verbatim{head: head, crlf: bytes.Contains(data, []byte("\r\n"))}
	post := &Post{keep: keep, Body: strings.ReplaceAll(string(body), "\r\n", "\n")}
	if len(head) > 0 {
		// Other tools' front matter need not fit ours; then it is only kept.
		if p, err := ParsePost(bytes.TrimPrefix(data, utf8BOM)); err == nil {
			post.Meta = p.Meta
		}
	}
	post.Meta.ID = OutsideID(path)
	if post.Meta.Title == "" {
		post.Meta.Title = DeriveTitle(post.Body)
		if strings.TrimSpace(post.Body) == "" {
			post.Meta.Title = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		}
	}
	post.Meta.Updated = info.ModTime()
	return post, nil
}

var utf8BOM = []byte("\xef\xbb\xbf")

// splitOutside separates a leading byte order mark and front matter, with
// the blank lines that follow it, from the body.
func splitOutside(data []byte) (head, body []byte) {
	start := len(data) - len(bytes.TrimPrefix(data, utf8BOM))
	rest := data[start:]
	line, _, ok := bytes.Cut(rest, []byte("\n"))
	if !ok || string(bytes.TrimRight(line, "\r")) != "---" {
		return data[:start], rest
	}
	pos := len(line) + 1
	for pos < len(rest) {
		line, _, found := bytes.Cut(rest[pos:], []byte("\n"))
		pos += len(line)
		if found {
			pos++
		}
		if string(bytes.TrimRight(line, "\r")) != "---" {
			continue
		}
		for bytes.HasPrefix(rest[pos:], []byte("\n")) || bytes.HasPrefix(rest[pos:], []byte("\r\n")) {
			pos += bytes.IndexByte(rest[pos:], '\n') + 1
		}
		return data[:start+pos], rest[pos:]
	}
	return data[:start], rest // never closed: a horizontal rule, not front matter
}

// verbatim is what is written back unchanged around an outside file's body.
type verbatim struct {
	head []byte
	crlf bool
}

func (v *verbatim) bytes(body string) []byte {
	if v.crlf {
		body = strings.ReplaceAll(body, "\n", "\r\n")
	}
	return append(bytes.Clone(v.head), body...)
}
