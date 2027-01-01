// Package index reconciles the on-disk workspace with the SQLite index.
//
// Disk always wins: the index is rebuilt from files, never the reverse.
package index

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"sync"

	"github.com/corollad/cowrite/internal/store"
	"github.com/corollad/cowrite/internal/workspace"
)

type Index struct {
	ws  *workspace.Workspace
	db  *store.DB
	log *slog.Logger

	openMu sync.Mutex // held while the set of opened files changes
}

// DB exposes the index database for the watcher.
func (ix *Index) DB() *store.DB { return ix.db }

func New(ws *workspace.Workspace, db *store.DB, log *slog.Logger) *Index {
	return &Index{ws: ws, db: db, log: log}
}

// Sync scans the workspace and brings the index in line with it.
//
// Files whose size and mtime are unchanged are skipped without hashing,
// which keeps startup cheap on a large workspace.
// indexVersion is bumped whenever what gets derived from a file changes,
// such as how words are counted or titles cleaned. Unchanged files are
// normally skipped, so without this an existing post would keep the old
// numbers until someone happened to edit it.
const indexVersion = "4"

const settingIndexVersion = "index.version"

// Sync scans the workspace and brings the index in line with it.
//
// Files whose size and mtime are unchanged are skipped without being read,
// which keeps startup cheap on a large workspace.
func (ix *Index) Sync() error {
	// Read again each time: another process may have changed them.
	if err := ix.loadOpened(); err != nil {
		return err
	}
	known, err := ix.db.AllPaths()
	if err != nil {
		return err
	}

	stored, _ := ix.db.GetSetting(settingIndexVersion)
	rebuild := stored != indexVersion
	if rebuild {
		ix.log.Info("index format changed, reindexing every post",
			"from", stored, "to", indexVersion)
	}

	// Presence is recorded before a file is read, so one that fails to
	// parse still counts as existing and keeps its place in the list.
	seen := make(map[string]bool, len(known))
	entries, err := ix.ws.Scan(func(relPath string, info fs.FileInfo) bool {
		seen[relPath] = true
		prior, ok := known[relPath]
		if !ok || prior.Size != info.Size() || prior.MTime != info.ModTime().Unix() {
			return true
		}
		if prior.Hidden {
			return false // taken off the list on purpose and not edited since
		}
		return rebuild || prior.DeletedAt != nil
	})
	if err != nil {
		return err
	}

	indexed := make(map[string]bool, len(entries))
	for _, e := range entries {
		if err := ix.upsert(e); err != nil {
			ix.log.Warn("index entry failed", "path", e.RelPath, "err", err)
			continue
		}
		indexed[e.Post.Meta.ID] = true
	}
	if rebuild {
		if err := ix.db.SetSetting(settingIndexVersion, indexVersion); err != nil {
			ix.log.Warn("record index version failed", "err", err)
		}
	}

	// Anything indexed but no longer on disk is gone.
	for relPath, p := range known {
		if seen[relPath] || p.DeletedAt != nil || indexed[p.ID] { // indexed: only moved
			continue
		}
		if err := ix.db.SoftDeletePost(p.ID); err != nil {
			ix.log.Warn("soft delete failed", "path", relPath, "err", err)
		}
		if err := ix.db.RemoveFromSearch(p.ID); err != nil {
			ix.log.Warn("search removal failed", "path", relPath, "err", err)
		}
	}
	return nil
}

// IndexFile reindexes a single file, used by the watcher.
func (ix *Index) IndexFile(path string) error {
	e, err := ix.ws.Load(path)
	if err != nil {
		return err
	}
	return ix.upsert(*e)
}

// upsert writes one entry, assigning identity to files that lack front
// matter so hand-dropped markdown becomes a first-class post.
func (ix *Index) upsert(e workspace.Entry) error {
	post := e.Post
	if ix.isCopy(e) {
		post.Meta.ID = ""
	}
	if post.Meta.ID == "" {
		post.EnsureIDs(e.MTime)
		saved, err := ix.ws.Save(e.Path, post, e.Hash)
		if err != nil {
			return fmt.Errorf("stamp identity onto %s: %w", e.RelPath, err)
		}
		e.Hash, e.Size, e.MTime = saved.Hash, saved.Size, saved.MTime
	}

	created := post.Meta.Created
	if created.IsZero() {
		created = e.MTime
	}
	updated := post.Meta.Updated
	if updated.IsZero() {
		updated = e.MTime
	}

	if err := ix.db.IndexForSearch(post.Meta.ID, post.Meta.Title, post.Body); err != nil {
		ix.log.Warn("search index failed", "post", e.RelPath, "err", err)
	}

	props, err := json.Marshal(post.Props())
	if err != nil {
		return fmt.Errorf("encode properties: %w", err)
	}
	if err := ix.db.SetLinks(post.Meta.ID, ix.ws.PageLinks(e)); err != nil {
		ix.log.Warn("link index failed", "post", e.RelPath, "err", err)
	}

	return ix.db.UpsertPost(&store.Post{
		ID:          post.Meta.ID,
		Path:        e.RelPath,
		Title:       workspace.PlainTitle(post.Meta.Title),
		Slug:        workspace.Slugify(post.Meta.Title),
		Tags:        store.EncodeTags(post.Meta.Tags),
		ContentHash: e.Hash,
		MTime:       e.MTime.Unix(),
		Size:        e.Size,
		WordCount:   workspace.WordCount(post.Body),
		CreatedAt:   created.Unix(),
		UpdatedAt:   updated.Unix(),
		Icon:        post.Icon(),
		Cover:       post.Meta.Cover,
		Props:       string(props),
	})
}

// isCopy reports whether a file has its ID from another that is still there,
// as when it was duplicated in the file manager or by a syncing service. With
// one ID between them only one would be listed, and a save could go to the
// other.
func (ix *Index) isCopy(e workspace.Entry) bool {
	id := e.Post.Meta.ID
	if id == "" || workspace.IsOutside(e.RelPath) {
		return false
	}
	prior, err := ix.db.GetPost(id)
	if err != nil || prior.Path == e.RelPath {
		return false
	}
	// Renamed, if only in the case of its letters, it is still the same file.
	path := ix.ws.Abs(prior.Path)
	there, err := os.Stat(path)
	if err != nil {
		return false
	}
	if here, err := os.Stat(e.Path); err != nil || os.SameFile(here, there) {
		return false
	}
	other, err := ix.ws.Load(path)
	return err == nil && other.Post.Meta.ID == id
}

// Remove marks a path as deleted in the index.
func (ix *Index) Remove(relPath string) error {
	p, err := ix.db.GetPostByPath(relPath)
	if err != nil {
		return err
	}
	return ix.db.SoftDeletePost(p.ID)
}
