package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

// A folder with this file in it is a database: the articles right inside it
// are its rows, and their front matter fields its columns. The file only
// says how to show them, so without it nothing is lost.
const databaseFile = ".database.json"

type Database struct {
	Icon       string     `json:"icon,omitempty"`
	Properties []Property `json:"properties"`
	Views      []View     `json:"views"`
}

type Property struct {
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	Options []Option `json:"options,omitempty"`
}

type Option struct {
	Name  string `json:"name"`
	Color string `json:"color,omitempty"`
}

type View struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
	// Group is the property whose values are the columns of a board, and
	// Date the one that places a page on a calendar.
	Group   string   `json:"group,omitempty"`
	Date    string   `json:"date,omitempty"`
	Any     bool     `json:"any,omitempty"` // one matching filter is enough
	Filters []Filter `json:"filters,omitempty"`
	Sorts   []Sort   `json:"sorts,omitempty"`
	Hidden  []string `json:"hidden,omitempty"`
}

type Filter struct {
	Prop  string `json:"prop"`
	Op    string `json:"op"`
	Value any    `json:"value,omitempty"`
}

type Sort struct {
	Prop string `json:"prop"`
	Desc bool   `json:"desc,omitempty"`
}

// The last three show what every page has anyway.
var propertyTypes = []string{"text", "number", "select", "multi", "date", "checkbox", "url", "tags", "created", "updated"}
var viewTypes = []string{"table", "board", "gallery", "list", "calendar"}

func (d *Database) check() error {
	seen := map[string]bool{}
	for i := range d.Properties {
		p := &d.Properties[i]
		name, err := PropName(p.Name)
		if err != nil {
			return err
		}
		if p.Name = name; seen[name] {
			return Invalid("已经有叫「%s」的属性", name)
		}
		seen[name] = true
		if !slices.Contains(propertyTypes, p.Type) {
			return Invalid("不支持的属性类型「%s」", p.Type)
		}
		options := map[string]bool{}
		for _, o := range p.Options {
			if strings.TrimSpace(o.Name) == "" || options[o.Name] {
				return Invalid("「%s」的选项重复或为空", name)
			}
			options[o.Name] = true
		}
	}
	if len(d.Views) == 0 {
		return Invalid("至少要有一个视图")
	}
	ids := map[string]bool{}
	for _, v := range d.Views {
		if v.ID == "" || ids[v.ID] || !slices.Contains(viewTypes, v.Type) || utf8.RuneCountInString(v.Name) > 50 {
			return Invalid("视图的设置不对")
		}
		ids[v.ID] = true
	}
	if len(d.Icon) > 64 {
		return Invalid("图标只能是一个表情")
	}
	return nil
}

// LoadDatabase reads the settings of a database folder. The error is
// fs.ErrNotExist if the folder is not one.
func (w *Workspace) LoadDatabase(key string) (*Database, error) {
	dir, err := w.Folder(key)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(dir, databaseFile))
	if err != nil {
		return nil, fmt.Errorf("read database: %w", err)
	}
	var d Database
	if err := json.Unmarshal(data, &d); err != nil {
		return nil, Invalid("%s/%s 的格式坏了：%v", key, databaseFile, err)
	}
	return &d, nil
}

// SaveDatabase writes the settings, which makes the folder a database.
func (w *Workspace) SaveDatabase(key string, d *Database) error {
	dir, err := w.Folder(key)
	if err != nil {
		return err
	}
	if dir == w.PostsDir() {
		return Invalid("最上层的目录不能变成数据库，请先建一个文件夹")
	}
	if err := d.check(); err != nil {
		return err
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return Invalid("找不到这个文件夹")
	}
	data, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return fmt.Errorf("encode database: %w", err)
	}
	return WriteAtomic(filepath.Join(dir, databaseFile), append(data, '\n'), 0o644)
}

// RemoveDatabase makes a database an ordinary folder again. Pages keep
// their properties.
func (w *Workspace) RemoveDatabase(key string) error {
	dir, err := w.Folder(key)
	if err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(dir, databaseFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove database: %w", err)
	}
	return nil
}

// Databases lists the folders that are databases.
func (w *Workspace) Databases() []string {
	out := []string{}
	_ = filepath.WalkDir(w.PostsDir(), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && path != w.PostsDir() && skipDir(d.Name()) {
			return filepath.SkipDir
		}
		if !d.IsDir() && d.Name() == databaseFile && filepath.Dir(path) != w.PostsDir() {
			out = append(out, filepath.ToSlash(w.Key(filepath.Dir(path))))
		}
		return nil
	})
	return out
}

func isDatabase(dir string) bool { return exists(filepath.Join(dir, databaseFile)) }

// EditRows changes every page of a database for which change returns true,
// and returns the files written.
func (w *Workspace) EditRows(key string, change func(p *Post) bool) ([]string, error) {
	dir, err := w.Folder(key)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read database: %w", err)
	}
	var written []string
	for _, f := range entries {
		if f.IsDir() || !strings.HasSuffix(f.Name(), ".md") || strings.HasPrefix(f.Name(), ".") {
			continue
		}
		e, err := w.Load(filepath.Join(dir, f.Name()))
		if err != nil {
			continue // a file that cannot be read is not shown as a row either
		}
		if !change(e.Post) {
			continue
		}
		if _, err := w.Save(e.Path, e.Post, e.Hash); err != nil {
			return written, err
		}
		written = append(written, e.Path)
	}
	return written, nil
}

// RenameProp gives a property's value another name.
func (p *Post) RenameProp(from, to string) bool {
	v, ok := p.Meta.Extra[from]
	if !ok || from == to {
		return false
	}
	delete(p.Meta.Extra, from)
	p.Meta.Extra[to] = v
	return true
}

// RenameOption changes one value of a property, or drops it if to is empty.
func (p *Post) RenameOption(prop, from, to string) bool {
	switch v := p.Meta.Extra[prop].(type) {
	case string:
		if v != from {
			return false
		}
		if to == "" {
			delete(p.Meta.Extra, prop)
		} else {
			p.Meta.Extra[prop] = to
		}
		return true
	case []any:
		i := slices.Index(v, any(from))
		if i < 0 {
			return false
		}
		if to == "" || slices.Contains(v, any(to)) {
			v = slices.Delete(v, i, i+1)
		} else {
			v[i] = to
		}
		if len(v) == 0 {
			delete(p.Meta.Extra, prop)
		} else {
			p.Meta.Extra[prop] = v
		}
		return true
	}
	return false
}
