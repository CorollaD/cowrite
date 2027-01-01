package secret

import (
	"os"
	"path/filepath"
	"testing"
)

// Without a keyring the keys used to be written into the workspace, which
// may be synced or shared.
func TestFileMovesOutOfWorkspace(t *testing.T) {
	config, workspace := t.TempDir(), t.TempDir()
	old := filepath.Join(workspace, "secrets.json")
	if err := os.WriteFile(old, []byte(`{"one": "from workspace", "two": "kept"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config, "secrets.json"), []byte(`{"one": "newer"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s := New(config, workspace)
	s.useFile = true // never the developer's own keyring
	for key, want := range map[string]string{"one": "newer", "two": "kept"} {
		if got, err := s.Get(key); err != nil || got != want {
			t.Errorf("Get(%q) = %q, %v, want %q", key, got, err, want)
		}
	}
	if err := s.Set("three", "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("the workspace still holds the keys (%v)", err)
	}
	again := New(config, workspace)
	again.useFile = true
	if got, err := again.Get("two"); err != nil || got != "kept" {
		t.Errorf("after a restart: %q, %v", got, err)
	}
}
