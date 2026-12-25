package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Trashed is a deleted file that can still be put back.
type Trashed struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Path      string `json:"path"` // where it was, relative to the workspace
	DeletedAt int64  `json:"deletedAt"`
}

// Each deleted file has a directory of its own in the trash, holding the
// file under its own name and a note of where it was.
const trashNote = "trashed.json"

func (w *Workspace) trashDir() string { return filepath.Join(w.MetaDir(), "trash") }

var trashID = regexp.MustCompile(`^[0-9a-f-]{36}$`)

// Trash moves a file of the workspace into the trash.
func (w *Workspace) Trash(path, title string) error {
	rel, err := filepath.Rel(w.Root, path)
	if err != nil || !filepath.IsLocal(rel) {
		return Invalid("只能删除文章目录里的文件")
	}
	t := Trashed{ID: uuid.NewString(), Title: title, Path: filepath.ToSlash(rel), DeletedAt: time.Now().Unix()}
	dir := filepath.Join(w.trashDir(), t.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create trash: %w", err)
	}
	note, err := json.Marshal(t)
	if err == nil {
		err = WriteAtomic(filepath.Join(dir, trashNote), note, 0o644)
	}
	if err == nil {
		err = os.Rename(path, filepath.Join(dir, filepath.Base(path)))
	}
	if err != nil {
		_ = os.Remove(filepath.Join(dir, trashNote))
		_ = os.Remove(dir)
		return fmt.Errorf("move to trash: %w", err)
	}
	return nil
}

func (w *Workspace) trashed(id string) (t Trashed, file string, err error) {
	if !trashID.MatchString(id) {
		return t, "", Invalid("回收站里没有这一项")
	}
	dir := filepath.Join(w.trashDir(), id)
	data, err := os.ReadFile(filepath.Join(dir, trashNote))
	if err != nil {
		return t, "", Invalid("回收站里没有这一项")
	}
	if err := json.Unmarshal(data, &t); err != nil {
		return t, "", fmt.Errorf("read trash note: %w", err)
	}
	t.ID = id
	file = filepath.Join(dir, filepath.Base(filepath.FromSlash(t.Path)))
	if !filepath.IsLocal(filepath.FromSlash(t.Path)) || !exists(file) {
		return t, "", Invalid("回收站里的文件已经不在了")
	}
	return t, file, nil
}

// ListTrash lists what is in the trash, latest first.
func (w *Workspace) ListTrash() ([]Trashed, error) {
	entries, err := os.ReadDir(w.trashDir())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read trash: %w", err)
	}
	out := []Trashed{}
	for _, e := range entries {
		if t, _, err := w.trashed(e.Name()); err == nil {
			out = append(out, t)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].DeletedAt > out[j].DeletedAt })
	return out, nil
}

// ReadTrashed returns the text of a file in the trash.
func (w *Workspace) ReadTrashed(id string) (string, error) {
	_, file, err := w.trashed(id)
	if err != nil {
		return "", err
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

// Restore puts a file back where it was, under another name if that one
// has been taken since, and returns its path.
func (w *Workspace) Restore(id string) (string, error) {
	t, file, err := w.trashed(id)
	if err != nil {
		return "", err
	}
	to := filepath.Join(w.Root, filepath.FromSlash(t.Path))
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return "", fmt.Errorf("restore: %w", err)
	}
	ext := filepath.Ext(to)
	to = freePath(filepath.Dir(to), strings.TrimSuffix(filepath.Base(to), ext), ext)
	if data, err := os.ReadFile(file); err == nil {
		w.markSelfWritten(to, HashContent(data))
	}
	if err := os.Rename(file, to); err != nil {
		return "", fmt.Errorf("restore: %w", err)
	}
	return to, w.dropTrashed(id)
}

// Purge deletes one item in the trash for good.
func (w *Workspace) Purge(id string) error {
	_, file, err := w.trashed(id)
	if err != nil {
		return err
	}
	if err := os.Remove(file); err != nil {
		return fmt.Errorf("delete for good: %w", err)
	}
	return w.dropTrashed(id)
}

func (w *Workspace) dropTrashed(id string) error {
	dir := filepath.Join(w.trashDir(), id)
	_ = os.Remove(filepath.Join(dir, trashNote))
	_ = os.Remove(dir)
	return nil
}
