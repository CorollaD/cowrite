package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// Sections are folders right inside the posts tree that are shown beside
// it, at the top level, rather than in it. Which ones, and in what order, is
// all there is to it: on disk they are folders like any other.

func (w *Workspace) sectionsFile() string { return filepath.Join(w.MetaDir(), "sections.json") }

func (w *Workspace) readSections() ([]string, error) {
	data, err := os.ReadFile(w.sectionsFile())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read sections: %w", err)
	}
	var names []string
	if json.Unmarshal(data, &names) != nil {
		return nil, nil // damaged; the folders are shown among the articles
	}
	return names, nil
}

func (w *Workspace) writeSections(names []string) error {
	data, err := json.MarshalIndent(names, "", "  ")
	if err != nil {
		return err
	}
	return WriteAtomic(w.sectionsFile(), append(data, '\n'), 0o644)
}

func (w *Workspace) isSectionDir(name string) bool {
	if name != filepath.Base(name) || skipDir(name) {
		return false
	}
	info, err := os.Lstat(filepath.Join(w.PostsDir(), name))
	return err == nil && info.IsDir()
}

// Sections returns the names of those that are there.
func (w *Workspace) Sections() []string {
	w.orderMu.Lock()
	defer w.orderMu.Unlock()
	names, _ := w.readSections()
	out := []string{}
	for _, name := range names {
		if w.isSectionDir(name) && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

// SetSections says which folders are sections, in the order to show them.
func (w *Workspace) SetSections(names []string) error {
	for i, name := range names {
		if !w.isSectionDir(name) || slices.Contains(names[:i], name) {
			return Invalid("找不到文件夹 %s", name)
		}
	}
	if names == nil {
		names = []string{}
	}
	w.orderMu.Lock()
	defer w.orderMu.Unlock()
	return w.writeSections(names)
}

// MoveSections follows sections that were renamed. One that was put into
// another folder is no longer one.
func (w *Workspace) MoveSections(moves []Moved) error {
	w.orderMu.Lock()
	defer w.orderMu.Unlock()
	names, err := w.readSections()
	if err != nil {
		return err
	}
	next := []string{}
	for _, name := range names {
		path := filepath.Join(w.PostsDir(), name)
		to := MovedPath(path, moves)
		if to == path || filepath.Dir(to) == w.PostsDir() {
			next = append(next, filepath.Base(to))
		}
	}
	if slices.Equal(names, next) {
		return nil
	}
	return w.writeSections(next)
}
