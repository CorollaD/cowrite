package index

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/corollad/cowrite/internal/store"
	"github.com/corollad/cowrite/internal/workspace"
)

func setup(t *testing.T) (*Index, *workspace.Workspace, *store.DB) {
	t.Helper()
	dir := t.TempDir()
	ws, err := workspace.New(dir)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}
	db, err := store.Open(filepath.Join(dir, ".cowrite", "index.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(ws, db, log), ws, db
}

func writePost(t *testing.T, ws *workspace.Workspace, body string) string {
	t.Helper()
	now := time.Now()
	p := &workspace.Post{Body: body}
	p.EnsureIDs(now)
	path := ws.NewPostPath(p.Meta.Title)
	if _, err := ws.Save(path, p, ""); err != nil {
		t.Fatalf("Save: %v", err)
	}
	return path
}

func TestSyncIndexesPosts(t *testing.T) {
	ix, ws, db := setup(t)
	writePost(t, ws, "# One\n\n你好世界\n")
	writePost(t, ws, "# Two\n\nhello there\n")

	if err := ix.Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	posts, err := db.ListPosts()
	if err != nil {
		t.Fatalf("ListPosts: %v", err)
	}
	if len(posts) != 2 {
		t.Fatalf("indexed %d posts, want 2", len(posts))
	}
}

// A file dropped in by hand has no front matter; the index must give it an
// identity rather than skipping it.
func TestSyncStampsIdentityOnBareMarkdown(t *testing.T) {
	ix, ws, db := setup(t)
	path := filepath.Join(ws.PostsDir(), "dropped-in.md")
	if err := os.WriteFile(path, []byte("# Dropped In\n\nbody\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	if err := ix.Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	posts, _ := db.ListPosts()
	if len(posts) != 1 {
		t.Fatalf("indexed %d posts, want 1", len(posts))
	}
	if posts[0].ID == "" {
		t.Error("no ID assigned")
	}
	if posts[0].Title != "Dropped In" {
		t.Errorf("title = %q, want %q", posts[0].Title, "Dropped In")
	}

	// The ID must be persisted back to the file, or it changes every scan.
	data, _ := os.ReadFile(path)
	parsed, _ := workspace.ParsePost(data)
	if parsed.Meta.ID != posts[0].ID {
		t.Errorf("ID not written back to file: %q vs %q", parsed.Meta.ID, posts[0].ID)
	}
}

func TestSyncSoftDeletesMissingFiles(t *testing.T) {
	ix, ws, db := setup(t)
	path := writePost(t, ws, "# Gone Soon\n")
	if err := ix.Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	if err := os.Remove(path); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if err := ix.Sync(); err != nil {
		t.Fatalf("Sync after delete: %v", err)
	}

	posts, _ := db.ListPosts()
	if len(posts) != 0 {
		t.Errorf("deleted file still listed: %d posts", len(posts))
	}
}

// Reindexing must be idempotent: IDs and rows stay stable across scans.
func TestSyncIsIdempotent(t *testing.T) {
	ix, ws, db := setup(t)
	writePost(t, ws, "# Stable\n\ncontent\n")

	if err := ix.Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	first, _ := db.ListPosts()

	for range 3 {
		if err := ix.Sync(); err != nil {
			t.Fatalf("resync: %v", err)
		}
	}
	again, _ := db.ListPosts()

	if len(again) != len(first) {
		t.Fatalf("post count drifted: %d -> %d", len(first), len(again))
	}
	if again[0].ID != first[0].ID {
		t.Errorf("ID changed across syncs: %s -> %s", first[0].ID, again[0].ID)
	}
}

// Changing how posts are measured must reach posts nobody has edited
// since; the size-and-mtime shortcut would otherwise keep stale numbers.
func TestSyncReindexesWhenFormatChanges(t *testing.T) {
	ix, ws, db := setup(t)
	writePost(t, ws, "# 标题\n\n正文内容\n")
	if err := ix.Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	// Simulate an index written by an older version with a stale count.
	posts, _ := db.ListPosts()
	stale := posts[0]
	stale.WordCount = 99999
	if err := db.UpsertPost(&stale); err != nil {
		t.Fatalf("seed stale row: %v", err)
	}
	if err := db.SetSetting(settingIndexVersion, "1"); err != nil {
		t.Fatalf("SetSetting: %v", err)
	}

	if err := ix.Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	posts, _ = db.ListPosts()
	if posts[0].WordCount == 99999 {
		t.Error("stale count survived a format change")
	}
	if v, _ := db.GetSetting(settingIndexVersion); v != indexVersion {
		t.Errorf("index version = %q, want %q", v, indexVersion)
	}
}

// A file whose front matter does not parse, say halfway through an edit in
// vim, is still there. It must not drop out of the list.
func TestSyncKeepsUnparsablePosts(t *testing.T) {
	ix, ws, db := setup(t)
	path := writePost(t, ws, "# 还在\n")
	if err := ix.Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if err := os.WriteFile(path, []byte("---\ntitle: [unclosed\n---\n\nbody\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := ix.Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if posts, _ := db.ListPosts(); len(posts) != 1 {
		t.Errorf("got %d posts, want the unparsable one kept", len(posts))
	}
}

// "Remove from the list but keep the file" has to outlast a restart, and
// editing the file afterwards brings it back.
func TestSyncKeepsHiddenPostsHidden(t *testing.T) {
	ix, ws, db := setup(t)
	path := writePost(t, ws, "# 藏起来\n")
	if err := ix.Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	posts, _ := db.ListPosts()
	if err := db.HidePost(posts[0].ID); err != nil {
		t.Fatalf("HidePost: %v", err)
	}

	// Neither a plain restart nor an index format change may revive it.
	for _, version := range []string{indexVersion, "0"} {
		if err := db.SetSetting(settingIndexVersion, version); err != nil {
			t.Fatalf("SetSetting: %v", err)
		}
		if err := ix.Sync(); err != nil {
			t.Fatalf("Sync: %v", err)
		}
		if posts, _ := db.ListPosts(); len(posts) != 0 {
			t.Fatalf("hidden post came back after a sync (index version %s)", version)
		}
	}

	e, err := ws.Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	e.Post.Body = "# 藏起来\n\n又改了\n"
	if _, err := ws.Save(path, e.Post, e.Hash); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := ix.Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if posts, _ := db.ListPosts(); len(posts) != 1 {
		t.Error("an edited file should be listed again")
	}
}

// A file that vanished and came back unchanged was never hidden by the
// user, so it is listed again.
func TestSyncRevivesReturnedFile(t *testing.T) {
	ix, ws, db := setup(t)
	path := writePost(t, ws, "# 回来\n")
	aside := filepath.Join(t.TempDir(), "aside.md")
	for _, move := range [][2]string{{path, path}, {path, aside}, {aside, path}} {
		if err := os.Rename(move[0], move[1]); err != nil {
			t.Fatalf("Rename: %v", err)
		}
		if err := ix.Sync(); err != nil {
			t.Fatalf("Sync: %v", err)
		}
	}
	if posts, _ := db.ListPosts(); len(posts) != 1 {
		t.Errorf("got %d posts, want 1", len(posts))
	}
}

func TestSyncFollowsMovedPost(t *testing.T) {
	ix, ws, db := setup(t)
	path := writePost(t, ws, "# 搬家\n")
	if err := ix.Sync(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, filepath.Join(ws.PostsDir(), "moved.md")); err != nil {
		t.Fatal(err)
	}
	if err := ix.Sync(); err != nil {
		t.Fatal(err)
	}
	if posts, _ := db.ListPosts(); len(posts) != 1 {
		t.Errorf("%d posts after a move, want 1", len(posts))
	}
}

// A copy made in the file manager has the ID of the original. Both must be
// listed, each under an ID that stays with its file.
func TestSyncTellsCopiesApart(t *testing.T) {
	ix, ws, db := setup(t)
	path := writePost(t, ws, "# 原件\n")
	if err := ix.Sync(); err != nil {
		t.Fatal(err)
	}
	before, err := db.ListPosts()
	if err != nil || len(before) != 1 {
		t.Fatalf("posts = %+v, %v", before, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), "a copy.md"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := ix.Sync(); err != nil {
			t.Fatal(err)
		}
		after, err := db.ListPosts()
		if err != nil || len(after) != 2 {
			t.Fatalf("%d posts listed, want the original and its copy (%v)", len(after), err)
		}
		kept, err := db.GetPost(before[0].ID)
		if err != nil || kept.Path != before[0].Path {
			t.Errorf("the original's ID now leads to %+v (%v)", kept, err)
		}
	}
}
