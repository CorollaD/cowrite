package index

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/corollad/cowrite/internal/store"
	"github.com/corollad/cowrite/internal/workspace"
	"github.com/fsnotify/fsnotify"
)

func setupWatcher(t *testing.T) (*Watcher, *workspace.Workspace, chan Change) {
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

	ix := New(ws, db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	changes := make(chan Change, 8)
	w := NewWatcher(ix, ws, func(c Change) { changes <- c })

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = w.Run(ctx) }()
	time.Sleep(200 * time.Millisecond) // let the watcher start

	return w, ws, changes
}

func TestWatcherReportsExternalEdit(t *testing.T) {
	_, ws, changes := setupWatcher(t)

	path := filepath.Join(ws.PostsDir(), "external.md")
	if err := os.WriteFile(path, []byte("# From another editor\n\nbody\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	select {
	case c := <-changes:
		if c.Kind != "updated" {
			t.Errorf("kind = %q, want updated", c.Kind)
		}
		if c.RelPath == "" {
			t.Error("change carries no path")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("external edit was not reported")
	}
}

// The failure this prevents: the server saves a file, the watcher sees it,
// tells the browser the file changed, the browser reloads and saves again.
func TestWatcherIgnoresOwnWrites(t *testing.T) {
	_, ws, changes := setupWatcher(t)

	post := &workspace.Post{Body: "# Written by the server\n"}
	post.EnsureIDs(time.Now())
	path := ws.NewPostPath(post.Meta.Title)
	if _, err := ws.Save(path, post, ""); err != nil {
		t.Fatalf("Save: %v", err)
	}

	select {
	case c := <-changes:
		t.Fatalf("our own write was reported as an external change: %+v", c)
	case <-time.After(1200 * time.Millisecond):
		// nothing reported, which is correct
	}
}

// A copy made in the file manager has the original's ID until it is indexed.
func TestWatcherReportsCopyAsItself(t *testing.T) {
	_, ws, changes := setupWatcher(t)
	next := func() Change {
		select {
		case c := <-changes:
			return c
		case <-time.After(3 * time.Second):
			t.Fatal("change was not reported")
			return Change{}
		}
	}
	text := []byte("---\nid: one\n---\n\n# a\n")
	if err := os.WriteFile(filepath.Join(ws.PostsDir(), "a.md"), text, 0o644); err != nil {
		t.Fatal(err)
	}
	if c := next(); c.PostID != "one" {
		t.Fatalf("original reported as %+v", c)
	}
	if err := os.WriteFile(filepath.Join(ws.PostsDir(), "a 2.md"), text, 0o644); err != nil {
		t.Fatal(err)
	}
	if c := next(); c.PostID == "one" {
		t.Errorf("the copy is reported as the original: %+v", c)
	}
}

func TestWatcherReportsDeletion(t *testing.T) {
	_, ws, changes := setupWatcher(t)

	path := filepath.Join(ws.PostsDir(), "doomed.md")
	if err := os.WriteFile(path, []byte("# Doomed\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	select {
	case <-changes:
	case <-time.After(3 * time.Second):
		t.Fatal("creation was not reported")
	}

	if err := os.Remove(path); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	select {
	case c := <-changes:
		if c.Kind != "removed" {
			t.Errorf("kind = %q, want removed", c.Kind)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("deletion was not reported")
	}
}

// Editors write a temp file and rename it, so one save produces several
// events; they must collapse into a single notification.
func TestWatcherDebouncesRapidWrites(t *testing.T) {
	_, ws, changes := setupWatcher(t)
	path := filepath.Join(ws.PostsDir(), "rapid.md")

	for i := range 5 {
		if err := os.WriteFile(path, []byte("# Rapid\n\nedit\n"+string(rune('a'+i))), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		time.Sleep(30 * time.Millisecond)
	}

	select {
	case <-changes:
	case <-time.After(3 * time.Second):
		t.Fatal("no change reported")
	}

	// Any further events should be few, not one per write.
	extra := 0
	for {
		select {
		case <-changes:
			extra++
		case <-time.After(800 * time.Millisecond):
			if extra > 1 {
				t.Errorf("debounce failed: %d extra notifications for one burst", extra)
			}
			return
		}
	}
}

func TestWatcherIgnoresNonMarkdown(t *testing.T) {
	_, ws, changes := setupWatcher(t)

	for _, name := range []string{"notes.txt", ".hidden.md", "image.png"} {
		if err := os.WriteFile(filepath.Join(ws.PostsDir(), name), []byte("x"), 0o644); err != nil {
			t.Fatalf("WriteFile %s: %v", name, err)
		}
	}

	select {
	case c := <-changes:
		t.Errorf("non-post file reported: %+v", c)
	case <-time.After(1200 * time.Millisecond):
	}
}

// A folder dropped in whole (git checkout, unzip, a Finder copy) arrives as
// one event for the folder; the posts inside it must still be found.
func TestWatcherIndexesNewDirectoryTree(t *testing.T) {
	_, ws, changes := setupWatcher(t)

	src := filepath.Join(t.TempDir(), "imported")
	if err := os.MkdirAll(filepath.Join(src, "deep"), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(src, "deep", "a.md"), []byte("# A\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := os.Rename(src, filepath.Join(ws.PostsDir(), "imported")); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	select {
	case c := <-changes:
		if filepath.Base(c.RelPath) != "a.md" || c.Kind != "updated" {
			t.Errorf("change = %+v", c)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("post in a new directory was not indexed")
	}
}

func TestWatcherKeepsUnparsablePosts(t *testing.T) {
	_, ws, changes := setupWatcher(t)
	path := filepath.Join(ws.PostsDir(), "half.md")
	if err := os.WriteFile(path, []byte("# Half\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	select {
	case <-changes:
	case <-time.After(3 * time.Second):
		t.Fatal("creation was not reported")
	}
	if err := os.WriteFile(path, []byte("---\ntitle: [unclosed\n---\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	select {
	case c := <-changes:
		t.Errorf("an unparsable file was reported as %q", c.Kind)
	case <-time.After(1200 * time.Millisecond):
	}
}

func TestWatcherFollowsOpenedFiles(t *testing.T) {
	w, _, changes := setupWatcher(t)
	folder, _ := filepath.EvalSymlinks(t.TempDir())
	single, _ := filepath.EvalSymlinks(t.TempDir())
	put := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	reported := func() string {
		select {
		case c := <-changes:
			return c.RelPath
		case <-time.After(time.Second):
			return ""
		}
	}
	file := filepath.Join(single, "one.md")
	put(file, "1")
	for _, p := range []string{folder, file} {
		if _, _, err := w.ix.Open(p); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(200 * time.Millisecond)

	put(file, "2")
	if got := reported(); got != file {
		t.Errorf("edit to the file reported as %q", got)
	}
	put(filepath.Join(single, "neighbour.md"), "x")
	if got := reported(); got != "" {
		t.Errorf("reported a neighbour: %s", got)
	}
	added := filepath.Join(folder, "new.md")
	put(added, "x")
	if got := reported(); got != added {
		t.Errorf("file added to the folder reported as %q", got)
	}
	if err := w.ix.Close(folder); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	put(added, "y")
	if got := reported(); got != "" {
		t.Errorf("reported %s after closing", got)
	}
}

// macOS merges a write with the change of attributes that comes with it.
func TestWatcherHandlesMergedEvents(t *testing.T) {
	ix, ws, _ := setup(t)
	w := NewWatcher(ix, ws, nil)
	path := filepath.Join(ws.PostsDir(), "a.md")
	scheduled := func(op fsnotify.Op) bool {
		w.handle(nil, fsnotify.Event{Name: path, Op: op})
		w.mu.Lock()
		defer w.mu.Unlock()
		timer, ok := w.pending[path]
		if ok {
			timer.Stop()
			delete(w.pending, path)
		}
		return ok
	}
	if scheduled(fsnotify.Chmod) {
		t.Error("a change of attributes alone was taken for an edit")
	}
	if !scheduled(fsnotify.Write | fsnotify.Chmod) {
		t.Error("a write reported together with a change of attributes was missed")
	}
}
