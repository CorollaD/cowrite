package index

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/corollad/cowrite/internal/store"
	"github.com/corollad/cowrite/internal/workspace"
)

// settingOpened lists what the user has opened from outside the workspace.
const settingOpened = "files.opened"

func (ix *Index) loadOpened() error {
	raw, err := ix.db.GetSetting(settingOpened)
	if err != nil {
		return fmt.Errorf("read opened files: %w", err)
	}
	var list []workspace.Opened
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &list); err != nil {
			ix.log.Warn("list of opened files is damaged", "err", err)
			return nil
		}
	}
	ix.ws.SetOpened(list)
	return nil
}

func (ix *Index) saveOpened(list []workspace.Opened) error {
	raw, err := json.Marshal(list)
	if err != nil {
		return err
	}
	if err := ix.db.SetSetting(settingOpened, string(raw)); err != nil {
		return fmt.Errorf("remember opened files: %w", err)
	}
	ix.ws.SetOpened(list)
	return nil
}

// Open adds a file or folder to the index where it is. For a file it
// returns the post to show.
func (ix *Index) Open(path string) (o workspace.Opened, postID string, err error) {
	o, err = ix.ws.Resolve(path)
	if err != nil {
		return o, "", err
	}
	ix.openMu.Lock()
	defer ix.openMu.Unlock()

	if !o.Dir {
		// Read before it is remembered, so a file that cannot be opened is not.
		e, err := ix.ws.Load(o.Path)
		if err != nil {
			return o, "", err
		}
		if !ix.ws.Includes(o.Path) {
			if err := ix.saveOpened(append(ix.ws.Opened(), o)); err != nil {
				return o, "", err
			}
		}
		if err := ix.upsert(*e); err != nil {
			return o, "", err
		}
		return o, e.Post.Meta.ID, nil
	}

	if list := ix.ws.Opened(); !slices.Contains(list, o) {
		if err := ix.saveOpened(append(list, o)); err != nil {
			return o, "", err
		}
	}
	// Opening it again also brings back what was taken off the list.
	posts, err := ix.db.AllPaths()
	if err != nil {
		return o, "", err
	}
	for key, p := range posts {
		if p.Hidden && workspace.IsOutside(key) && ix.ws.Includes(key) {
			if err := ix.IndexFile(key); err != nil {
				ix.log.Warn("reopen file failed", "path", key, "err", err)
			}
		}
	}
	return o, "", ix.Sync()
}

// Moved follows opened files to where they were moved. An opened file goes by
// its path, so what is recorded about it is brought to its new ID; the IDs
// that changed are returned, new by old.
func (ix *Index) Moved(moves []workspace.Moved) (map[string]string, error) {
	ix.openMu.Lock()
	defer ix.openMu.Unlock()
	list := ix.ws.Opened()
	if next := workspace.MoveOpened(list, moves); !slices.Equal(list, next) {
		if err := ix.saveOpened(next); err != nil {
			return nil, err
		}
	}
	known, err := ix.db.AllPaths()
	if err != nil {
		return nil, err
	}
	ids := map[string]string{}
	var changes []store.NewID
	for key, p := range known {
		if !workspace.IsOutside(key) {
			continue
		}
		if to := workspace.MovedPath(key, moves); to != key {
			id := workspace.OutsideID(to)
			ids[p.ID] = id
			changes = append(changes, store.NewID{Old: p.ID, New: id, Path: to})
		}
	}
	return ids, ix.db.ChangeIDs(changes)
}

// Close takes an opened file or folder off the list. The files stay as
// they are.
func (ix *Index) Close(path string) error {
	ix.openMu.Lock()
	defer ix.openMu.Unlock()
	list := ix.ws.Opened()
	kept := slices.DeleteFunc(slices.Clone(list), func(o workspace.Opened) bool { return o.Path == path })
	if len(kept) == len(list) {
		return nil
	}
	if err := ix.saveOpened(kept); err != nil {
		return err
	}
	return ix.Sync()
}
