package skill

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sample = "---\nname: 风格\ndescription: 我的风格\n---\n\n短句。\n"

func TestSaveListDelete(t *testing.T) {
	s := New(filepath.Join(t.TempDir(), "skills"))
	if _, err := s.Save(sample, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save(sample, ""); !errors.Is(err, ErrInvalid) {
		t.Errorf("a second skill took the same name: %v", err)
	}
	if _, err := s.Save(strings.ReplaceAll(sample, "\n", "\r\n"), "风格"); err != nil {
		t.Errorf("CRLF: %v", err)
	}
	all, err := s.List()
	if err != nil || len(all) != 1 || all[0].Description != "我的风格" || all[0].Error != "" {
		t.Fatalf("list = %+v, %v", all, err)
	}
	if err := s.Delete("风格"); err != nil {
		t.Fatal(err)
	}
	if all, _ := s.List(); len(all) != 0 {
		t.Errorf("still listed: %+v", all)
	}

	// Finder leaves a file of its own, and with it the folder stays.
	if err := os.MkdirAll(filepath.Join(s.Dir(), "风格"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.Dir(), "风格", ".DS_Store"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save(sample, ""); err != nil {
		t.Errorf("a deleted skill cannot be added again: %v", err)
	}
}

func TestRefusesBadSkills(t *testing.T) {
	dir := t.TempDir()
	s := New(filepath.Join(dir, "skills"))
	for _, bad := range []string{
		"", "no front matter", "---\nname: a\n", "---\nname: a\n---\n",
		"---\nname: ../../x\n---\n\nbody", "---\nname: a/b\n---\n\nbody",
	} {
		if _, err := s.Save(bad, ""); !errors.Is(err, ErrInvalid) {
			t.Errorf("Save(%q) = %v", bad, err)
		}
	}
	keep := filepath.Join(dir, "SKILL.md")
	if err := os.WriteFile(keep, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(".."); !errors.Is(err, ErrInvalid) {
		t.Errorf("Delete(..) = %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Error("deleted a file outside the skills folder")
	}
}
