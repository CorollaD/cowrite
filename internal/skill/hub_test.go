package skill

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/corollad/cowrite/skills"
)

func TestHubSkillsInstall(t *testing.T) {
	all, err := Hub(skills.Hub, "hub")
	if err != nil || len(all) == 0 {
		t.Fatalf("hub: %d skills, %v", len(all), err)
	}
	s := New(filepath.Join(t.TempDir(), "skills"))
	var names []string
	for _, sk := range all {
		if sk.Description == "" || sk.Category == "" {
			t.Errorf("%s lacks a description or category", sk.Name)
		}
		if _, err := s.Save(sk.Content, ""); err != nil {
			t.Errorf("install %s: %v", sk.Name, err)
		}
		names = append(names, sk.Name)
	}
	if _, err := s.Prompt(names); err != nil {
		t.Errorf("all of them together: %v", err)
	}
}

func TestParseLink(t *testing.T) {
	for link, want := range map[string]location{
		"o/r":                                   {"o", "r", "HEAD", ""},
		"https://github.com/o/r.git":            {"o", "r", "HEAD", ""},
		"https://github.com/o/r/tree/main/a/b/": {"o", "r", "main", "a/b"},
		"github.com/o/r/blob/v1/a/SKILL.md?plain=1#L":                    {"o", "r", "v1", "a/SKILL.md"},
		"https://raw.githubusercontent.com/o/r/refs/heads/main/SKILL.md": {"o", "r", "main", "SKILL.md"},
	} {
		if got, err := parseLink(link); err != nil || got != want {
			t.Errorf("parseLink(%q) = %+v, %v", link, got, err)
		}
	}
	for _, bad := range []string{
		"", "x", "https://evil.example/o/r", "http://127.0.0.1:8080/api/posts", "https://github.com@evil.example/o/r",
		"https://github.com/o/r/issues/1", "https://github.com/o/r/blob/main/README.md", "https://github.com/o/r/tree/main/../../x",
	} {
		if _, err := parseLink(bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("parseLink(%q) = %v", bad, err)
		}
	}
}

func TestFindOnGitHub(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/many/git/trees/HEAD":
			w.Write([]byte(`{"tree":[{"path":"a/SKILL.md","type":"blob"},{"path":"写作 b/SKILL.md","type":"blob"},{"path":"README.md","type":"blob"}]}`))
		case "/o/many/HEAD/写作 b/SKILL.md":
			w.Write([]byte(sample))
		case "/repos/o/away/git/trees/HEAD":
			http.Redirect(w, r, "http://elsewhere.invalid/", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	g := NewGitHub()
	g.API, g.Raw = srv.URL, srv.URL
	ctx := context.Background()

	_, choices, err := g.Find(ctx, "https://github.com/o/many")
	if err != nil || len(choices) != 2 {
		t.Fatalf("choices = %+v, %v", choices, err)
	}
	if sk, _, err := g.Find(ctx, choices[1].URL); err != nil || sk.Name != "风格" {
		t.Errorf("picked = %+v, %v", sk, err)
	}
	if sk, _, err := g.Find(ctx, "https://github.com/o/many/tree/HEAD/%E5%86%99%E4%BD%9C%20b"); err != nil || sk.Name != "风格" {
		t.Errorf("folder link = %+v, %v", sk, err)
	}
	if _, _, err := g.Find(ctx, "o/none"); !errors.Is(err, ErrInvalid) {
		t.Errorf("missing repository: %v", err)
	}
	if _, _, err := g.Find(ctx, "o/away"); err == nil {
		t.Error("followed a redirect to another host")
	}
}
