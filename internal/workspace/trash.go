package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Trashed is a deleted file or folder that can still be put back.
type Trashed struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// Path is where it was: relative to the workspace, or in full for what
	// was in an opened folder.
	Path      string `json:"path"`
	Folder    bool   `json:"folder,omitempty"`
	Pages     int    `json:"pages,omitempty"`   // articles in the folder, or under the page
	Section   int    `json:"section,omitempty"` // which section it was, counted from 1
	DeletedAt int64  `json:"deletedAt"`
}

// Each deleted item has a directory of its own in the trash, holding a note
// of where it was, the file under its own name, and as trashTree the folder,
// or the one with the pages under the file.
const (
	trashNote = "trashed.json"
	trashTree = "files"
)

func (w *Workspace) trashDir() string { return filepath.Join(w.MetaDir(), "trash") }

var trashID = regexp.MustCompile(`^[0-9a-f-]{36}$`)

// Trash moves a file into the trash, a page together with those under it.
func (w *Workspace) Trash(path, title string) (Trashed, error) {
	key, err := filepath.Rel(w.Root, path)
	if err != nil || !filepath.IsLocal(key) {
		key = path
		if w.openedRoot(filepath.Dir(path)) == "" {
			return Trashed{}, Invalid("这是从别处打开的文件，只能从列表移除")
		}
		if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
			return Trashed{}, Invalid("「%s」是指向别处的链接，不能在这里删除", filepath.Base(path))
		}
	}
	tree := ""
	if w.hasSubpages(path) {
		tree = SubpagesDir(path)
		if err := w.leavesNothingBehind(tree, path); err != nil {
			return Trashed{}, err
		}
	}
	return w.trash(Trashed{Title: title, Path: filepath.ToSlash(key)}, path, tree)
}

// TrashFolder moves a folder into the trash with all that is in it.
func (w *Workspace) TrashFolder(key string) (Trashed, error) {
	path, err := w.Dir(key)
	if err != nil {
		return Trashed{}, err
	}
	if path == w.PostsDir() {
		return w.trashLoose()
	}
	if w.isRoot(path) {
		return Trashed{}, Invalid("不能删除最上层的目录")
	}
	if info, err := os.Lstat(path); err != nil || !info.IsDir() {
		return Trashed{}, Invalid("找不到这个文件夹")
	}
	if err := w.leavesNothingBehind(path); err != nil {
		return Trashed{}, err
	}
	t := Trashed{Title: filepath.Base(path), Path: filepath.ToSlash(w.Key(path)), Folder: true}
	sections := w.Sections()
	if filepath.Dir(path) == w.PostsDir() {
		t.Section = slices.Index(sections, t.Title) + 1
	}
	if t, err = w.trash(t, "", path); err == nil && t.Section > 0 {
		// Another folder of that name would not be one.
		err = w.SetSections(slices.Delete(sections, t.Section-1, t.Section))
	}
	return t, err
}

// leavesNothingBehind refuses to delete a folder that something else, other
// than the articles in except, relies on.
func (w *Workspace) leavesNothingBehind(folder string, except ...string) error {
	if within(folder, w.Root) {
		return Invalid("文章目录就在这个文件夹里，不能删除")
	}
	if err := w.holdsOpened(folder); err != nil {
		return err
	}
	return w.imagesUsedAbove(folder, except...)
}

// holdsOpened refuses to delete what the user has opened by itself.
func (w *Workspace) holdsOpened(path string) error {
	for _, o := range w.Opened() {
		if within(path, o.Path) {
			return Invalid("里面的「%s」是单独打开的，先把它关闭", filepath.Base(o.Path))
		}
	}
	return nil
}

// Loose returns the paths of what is right inside the posts tree without
// being a section: what is shown as the articles.
func (w *Workspace) Loose() ([]string, error) {
	entries, err := os.ReadDir(w.PostsDir())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read posts: %w", err)
	}
	sections := w.Sections()
	var out []string
	for _, e := range entries {
		path := filepath.Join(w.PostsDir(), e.Name())
		if skipDir(e.Name()) || w.ignorable(path) || !e.IsDir() && !e.Type().IsRegular() ||
			e.IsDir() && slices.Contains(sections, e.Name()) {
			continue
		}
		out = append(out, path)
	}
	return out, nil
}

// trashLoose moves everything but the sections into the trash, as one item.
// The posts tree itself stays, being where new articles go.
func (w *Workspace) trashLoose() (Trashed, error) {
	loose, err := w.Loose()
	if err != nil {
		return Trashed{}, err
	}
	if len(loose) == 0 {
		return Trashed{}, Invalid("里面没有可以删除的内容")
	}
	t := Trashed{Title: "我的文章", Path: filepath.ToSlash(w.Key(w.PostsDir())), Folder: true}
	for _, path := range loose {
		if err := w.holdsOpened(path); err != nil {
			return Trashed{}, err
		}
		if info, err := os.Lstat(path); err == nil && (info.IsDir() || isMarkdown(path)) {
			_ = Opened{Path: path, Dir: info.IsDir()}.walk(func(string, fs.DirEntry) error { t.Pages++; return nil }, nil)
		}
	}
	if err := w.usedBySections(loose); err != nil {
		return Trashed{}, err
	}
	if t, err = w.trash(t, "", ""); err != nil {
		return t, err
	}
	tree := filepath.Join(w.trashDir(), t.ID, trashTree)
	if err = os.Mkdir(tree, 0o755); err == nil {
		err = moveAll(loose, tree, os.Rename)
	}
	if err != nil {
		// Only when empty: what could not be put back is still in there.
		if os.Remove(tree) == nil || !exists(tree) {
			w.dropTrashed(t.ID)
		}
		return t, fmt.Errorf("move to trash: %w", err)
	}
	return t, nil
}

// usedBySections refuses to delete images that articles in sections show.
func (w *Workspace) usedBySections(loose []string) error {
	for _, name := range w.Sections() {
		err := Opened{Path: filepath.Join(w.PostsDir(), name), Dir: true}.walk(func(path string, _ fs.DirEntry) error {
			post, err := w.Load(path)
			if err != nil {
				return nil
			}
			for _, src := range append(localImages(post.Post.Body), post.Post.Meta.Cover) {
				img := filepath.Join(filepath.Dir(path), src)
				if src != "" && exists(img) && slices.ContainsFunc(loose, func(l string) bool { return within(l, img) }) {
					return Invalid("「%s」用到了这个文件夹里的图片，移走后会显示不出来", filepath.Base(path))
				}
			}
			return nil
		}, nil)
		if err != nil {
			return err
		}
	}
	return nil
}

// moveAll moves files and folders into a directory, all of them or none.
func moveAll(paths []string, dir string, move func(from, to string) error) error {
	for i, path := range paths {
		if err := move(path, filepath.Join(dir, filepath.Base(path))); err != nil {
			for _, done := range paths[:i] {
				_ = os.Rename(filepath.Join(dir, filepath.Base(done)), done)
			}
			return err
		}
	}
	return nil
}

// trash moves a file, a folder, or both into the trash as one item.
func (w *Workspace) trash(t Trashed, file, tree string) (Trashed, error) {
	t.ID, t.DeletedAt = uuid.NewString(), time.Now().Unix()
	if tree != "" {
		_ = Opened{Path: tree, Dir: true}.walk(func(string, fs.DirEntry) error { t.Pages++; return nil }, nil)
	}
	dir := filepath.Join(w.trashDir(), t.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return t, fmt.Errorf("create trash: %w", err)
	}
	note, err := json.Marshal(t)
	if err == nil {
		err = WriteAtomic(filepath.Join(dir, trashNote), note, 0o644)
	}
	kept := filepath.Join(dir, filepath.Base(file))
	if err == nil && file != "" {
		err = os.Rename(file, kept)
	}
	if err == nil && tree != "" {
		if err = os.Rename(tree, filepath.Join(dir, trashTree)); err != nil && file != "" {
			_ = os.Rename(kept, file)
		}
	}
	if err == nil {
		return t, nil
	}
	w.dropTrashed(t.ID)
	if otherDisk(err) {
		return t, Invalid("它和文章目录不在同一个磁盘上，不能移到回收站")
	}
	return t, fmt.Errorf("move to trash: %w", err)
}

// trashed returns an item of the trash and where its parts are now; file is
// empty for a folder, and tree for a page without others under it.
func (w *Workspace) trashed(id string) (t Trashed, file, tree string, err error) {
	if !trashID.MatchString(id) {
		return t, "", "", Invalid("回收站里没有这一项")
	}
	dir := filepath.Join(w.trashDir(), id)
	data, err := os.ReadFile(filepath.Join(dir, trashNote))
	if err != nil {
		return t, "", "", Invalid("回收站里没有这一项")
	}
	if err := json.Unmarshal(data, &t); err != nil {
		return t, "", "", fmt.Errorf("read trash note: %w", err)
	}
	t.ID = id
	path := filepath.FromSlash(t.Path)
	if tree = filepath.Join(dir, trashTree); !exists(tree) {
		tree = ""
	}
	if !t.Folder {
		file = filepath.Join(dir, filepath.Base(path))
	}
	if !filepath.IsLocal(path) && !IsOutside(path) || t.Folder && tree == "" || !t.Folder && !exists(file) {
		return t, "", "", Invalid("回收站里的文件已经不在了")
	}
	return t, file, tree, nil
}

// ListTrash lists what is in the trash, latest first.
func (w *Workspace) ListTrash() ([]Trashed, error) {
	entries, err := os.ReadDir(w.trashDir())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read trash: %w", err)
	}
	out := []Trashed{}
	for _, e := range entries {
		if t, _, _, err := w.trashed(e.Name()); err == nil {
			out = append(out, t)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].DeletedAt > out[j].DeletedAt })
	return out, nil
}

// ReadTrashed returns the text of a file in the trash, or the names of the
// articles in a folder.
func (w *Workspace) ReadTrashed(id string) (string, error) {
	_, file, tree, err := w.trashed(id)
	if err != nil {
		return "", err
	}
	if file == "" {
		var names []string
		err := Opened{Path: tree, Dir: true}.walk(func(path string, _ fs.DirEntry) error {
			rel, err := filepath.Rel(tree, path)
			names = append(names, filepath.ToSlash(rel))
			return err
		}, nil)
		return strings.Join(names, "\n"), err
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("read trashed file: %w", err)
	}
	if post, err := ParsePost(data); err == nil {
		return post.Body, nil
	}
	return string(data), nil
}

// Restore puts an item back where it was, under another name if that one
// has been taken since, and returns its path.
func (w *Workspace) Restore(id string) (string, error) {
	t, file, tree, err := w.trashed(id)
	if err != nil {
		return "", err
	}
	to := w.Abs(filepath.FromSlash(t.Path))
	if to == w.PostsDir() {
		if done, err := w.restoreLoose(tree); err != nil {
			return "", err
		} else if done {
			w.dropTrashed(id)
			return to, nil
		}
		// Put back as a folder, what is in it still fits together.
		to = filepath.Join(to, t.Title)
	}
	dir, ext := filepath.Dir(to), ""
	if IsOutside(filepath.FromSlash(t.Path)) && w.openedRoot(dir) == "" {
		return "", Invalid("先打开它原来所在的文件夹，再恢复：%s", dir)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("restore: %w", err)
	}
	if file != "" {
		ext = filepath.Ext(to)
	}
	base := strings.TrimSuffix(filepath.Base(to), ext)
	taken := func(to string) bool {
		// A folder of the same name would become the page's subpages.
		return exists(to) || tree == "" && isMarkdown(to) && exists(SubpagesDir(to)) || tree != "" && (exists(strings.TrimSuffix(to, ext)) || besidePage(strings.TrimSuffix(to, ext)) != nil)
	}
	for i := 2; taken(to); i++ {
		to = filepath.Join(dir, fmt.Sprintf("%s-%d%s", base, i, ext))
	}
	if tree != "" {
		if err := w.renameDir(tree, strings.TrimSuffix(to, ext)); err != nil {
			return "", err
		}
	}
	if file != "" {
		if data, err := os.ReadFile(file); err == nil {
			w.markSelfWritten(to, HashContent(data))
		}
		if err := os.Rename(file, to); err != nil {
			if tree != "" {
				_ = os.Rename(strings.TrimSuffix(to, ext), tree)
			}
			return "", fmt.Errorf("restore: %w", err)
		}
	}
	w.dropTrashed(id)
	if t.Section > 0 {
		sections := w.Sections()
		return to, w.SetSections(slices.Insert(sections, min(t.Section-1, len(sections)), filepath.Base(to)))
	}
	return to, nil
}

// restoreLoose puts what trashLoose moved back among the articles, unless
// something there has taken one of the names since.
func (w *Workspace) restoreLoose(tree string) (bool, error) {
	entries, err := os.ReadDir(tree)
	if err != nil {
		return false, fmt.Errorf("restore: %w", err)
	}
	var paths []string
	for _, e := range entries {
		to := filepath.Join(w.PostsDir(), e.Name())
		if exists(to) || e.IsDir() && besidePage(to) != nil || !e.IsDir() && isMarkdown(to) && exists(SubpagesDir(to)) {
			return false, nil
		}
		paths = append(paths, filepath.Join(tree, e.Name()))
	}
	if err := os.MkdirAll(w.PostsDir(), 0o755); err != nil {
		return false, fmt.Errorf("restore: %w", err)
	}
	// renameDir will do for a file too.
	if err := moveAll(paths, w.PostsDir(), w.renameDir); err != nil {
		return false, err
	}
	_ = os.Remove(tree)
	return true, nil
}

// Purge deletes one item in the trash for good.
func (w *Workspace) Purge(id string) error {
	if _, _, _, err := w.trashed(id); err != nil {
		return err
	}
	if err := os.RemoveAll(filepath.Join(w.trashDir(), id)); err != nil {
		return fmt.Errorf("delete for good: %w", err)
	}
	return nil
}

// dropTrashed removes what is left of an item whose files are elsewhere.
func (w *Workspace) dropTrashed(id string) {
	dir := filepath.Join(w.trashDir(), id)
	_ = os.Remove(filepath.Join(dir, trashNote))
	_ = os.Remove(dir)
}
