// Package secret stores API keys outside the workspace.
//
// Keys never go into SQLite or the markdown tree: the workspace is meant to
// be safe to sync or commit to git, and an index file is meant to be
// disposable. The OS keyring is used where available.
package secret

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/corollad/cowrite/internal/workspace"
	"github.com/zalando/go-keyring"
)

const service = "cowrite"

// Store reads and writes secrets, falling back to a 0600 file when no OS
// keyring is available (headless Linux, CI, some containers).
type Store struct {
	fallbackPath string
	oldPath      string // where the file used to be, in the workspace

	mu       sync.Mutex
	fallback map[string]string
	useFile  bool
}

// New keeps the fallback file in dir, which must not be in the workspace:
// that may be synced or shared. Earlier versions did put it there, in
// oldDir, and what is found there is moved.
func New(dir, oldDir string) *Store {
	return &Store{fallbackPath: filepath.Join(dir, "secrets.json"), oldPath: filepath.Join(oldDir, "secrets.json")}
}

// NewFileOnly returns a store that never touches the OS keyring. Tests use
// it so they neither read nor overwrite the developer's real keys.
func NewFileOnly(dir string) *Store {
	return &Store{fallbackPath: filepath.Join(dir, "secrets.json"), useFile: true}
}

// Set stores a secret under key. An empty value deletes it.
func (s *Store) Set(key, value string) error {
	if value == "" {
		return s.Delete(key)
	}
	if !s.fileMode() {
		if err := keyring.Set(service, key, value); err == nil {
			return nil
		}
		// Keyring unavailable: switch to the file for the rest of the run.
		s.setFileMode()
	}
	return s.setFile(key, value)
}

func (s *Store) Get(key string) (string, error) {
	// An environment variable always wins: it is what people reach for
	// first locally, and it keeps keys out of any persistent store.
	if v := os.Getenv(envName(key)); v != "" {
		return v, nil
	}
	if !s.fileMode() {
		v, err := keyring.Get(service, key)
		if err == nil {
			return v, nil
		}
		if err == keyring.ErrNotFound {
			return "", nil
		}
		s.setFileMode()
	}
	return s.getFile(key)
}

func (s *Store) Delete(key string) error {
	if !s.fileMode() {
		if err := keyring.Delete(service, key); err == nil || err == keyring.ErrNotFound {
			return nil
		}
		s.setFileMode()
	}
	return s.setFile(key, "")
}

// envName maps a provider id to the env var people expect, so an existing
// OPENAI_API_KEY or DEEPSEEK_API_KEY is picked up with no configuration.
func envName(key string) string {
	k := strings.ToUpper(strings.ReplaceAll(key, "-", "_"))
	return k + "_API_KEY"
}

func (s *Store) fileMode() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.useFile
}

func (s *Store) setFileMode() {
	s.mu.Lock()
	s.useFile = true
	s.mu.Unlock()
}

func (s *Store) loadFileLocked() error {
	if s.fallback != nil {
		return nil
	}
	// Kept only once it parses: remembering an empty map here would let the
	// next Set write it over keys that are still recoverable by hand.
	stored, err := readFile(s.fallbackPath)
	if err != nil {
		return err
	}
	if s.oldPath != "" && s.oldPath != s.fallbackPath {
		old, err := readFile(s.oldPath)
		if err != nil {
			return err
		}
		for k, v := range old {
			if _, ok := stored[k]; !ok {
				stored[k] = v
			}
		}
		if len(old) > 0 {
			if err := s.writeFile(stored); err != nil {
				return err
			}
			if err := os.Remove(s.oldPath); err != nil {
				return fmt.Errorf("remove secrets from workspace: %w", err)
			}
		}
	}
	s.fallback = stored
	return nil
}

func readFile(path string) (map[string]string, error) {
	stored := make(map[string]string)
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return stored, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read secrets: %w", err)
	}
	if err := json.Unmarshal(data, &stored); err != nil {
		return nil, fmt.Errorf("parse secrets: %w", err)
	}
	if stored == nil { // the file says null
		stored = make(map[string]string)
	}
	return stored, nil
}

func (s *Store) getFile(key string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadFileLocked(); err != nil {
		return "", err
	}
	return s.fallback[key], nil
}

func (s *Store) setFile(key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadFileLocked(); err != nil {
		return err
	}
	if value == "" {
		delete(s.fallback, key)
	} else {
		s.fallback[key] = value
	}
	return s.writeFile(s.fallback)
}

func (s *Store) writeFile(secrets map[string]string) error {
	data, err := json.MarshalIndent(secrets, "", "  ")
	if err != nil {
		return fmt.Errorf("encode secrets: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(s.fallbackPath), 0o700); err != nil {
		return fmt.Errorf("create secrets dir: %w", err)
	}
	// 0600: readable only by the user who owns it.
	if err := workspace.WriteAtomic(s.fallbackPath, data, 0o600); err != nil {
		return fmt.Errorf("write secrets: %w", err)
	}
	return nil
}
