package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Order is how the user arranged the tree by hand: for a folder's key, the
// names of the files and folders in it, first to last. A folder that was
// never arranged is not in it, and a name missing from it comes after.
type Order map[string][]string

func (w *Workspace) orderFile() string { return filepath.Join(w.MetaDir(), "order.json") }

func (w *Workspace) readOrder() (Order, error) {
	data, err := os.ReadFile(w.orderFile())
	if errors.Is(err, os.ErrNotExist) {
		return Order{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read order: %w", err)
	}
	o := Order{}
	if err := json.Unmarshal(data, &o); err != nil || o == nil {
		return Order{}, nil // damaged; only the arrangement is lost
	}
	return o, nil
}

func (w *Workspace) writeOrder(o Order) error {
	data, err := json.MarshalIndent(o, "", "  ")
	if err != nil {
		return err
	}
	return WriteAtomic(w.orderFile(), append(data, '\n'), 0o644)
}

// Order returns the arrangement, empty if there is none to be read.
func (w *Workspace) Order() Order {
	w.orderMu.Lock()
	defer w.orderMu.Unlock()
	o, err := w.readOrder()
	if err != nil {
		return Order{}
	}
	return o
}

// SetOrder arranges one folder. No names puts it back to the default.
func (w *Workspace) SetOrder(key string, names []string) error {
	dir, err := w.Folder(key)
	if err != nil {
		return err
	}
	var kept []string
	for _, n := range names {
		if n == "" || n != filepath.Base(n) || strings.ContainsAny(n, `/\`) {
			return Invalid("顺序里有不能用的名字「%s」", n)
		}
		if !slices.Contains(kept, n) && exists(filepath.Join(dir, n)) {
			kept = append(kept, n)
		}
	}
	w.orderMu.Lock()
	defer w.orderMu.Unlock()
	o, err := w.readOrder()
	if err != nil {
		return err
	}
	key = filepath.ToSlash(w.Key(dir))
	if len(kept) == 0 {
		delete(o, key)
	} else {
		o[key] = kept
	}
	return w.writeOrder(o)
}

// MoveOrder keeps the arrangement of what was moved. Renamed in place, an
// item keeps its position; in another folder it has none yet.
func (w *Workspace) MoveOrder(moves []Moved) error {
	w.orderMu.Lock()
	defer w.orderMu.Unlock()
	o, err := w.readOrder()
	if err != nil || len(o) == 0 {
		return err
	}
	changed := false
	for _, m := range moves {
		if m.From == m.To {
			continue
		}
		from, to := filepath.ToSlash(w.Key(m.From)), filepath.ToSlash(w.Key(m.To))
		next := Order{}
		for key, names := range o {
			if key == from || strings.HasPrefix(key, from+"/") {
				key, changed = to+strings.TrimPrefix(key, from), true
			}
			next[key] = names
		}
		o = next
		parent := filepath.ToSlash(w.Key(filepath.Dir(m.From)))
		at := slices.Index(o[parent], filepath.Base(m.From))
		if at < 0 {
			continue
		}
		changed = true
		if filepath.Dir(m.From) == filepath.Dir(m.To) {
			o[parent][at] = filepath.Base(m.To)
		} else if o[parent] = slices.Delete(o[parent], at, at+1); len(o[parent]) == 0 {
			delete(o, parent)
		}
	}
	if !changed {
		return nil
	}
	return w.writeOrder(o)
}
