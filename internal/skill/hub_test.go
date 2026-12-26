package skill

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/corollad/cowrite/skills"
)

func TestHubSkillsInstall(t *testing.T) {
	all, err := Hub(skills.Hub, "hub")
	if err != nil || len(all) == 0 {
		t.Fatalf("hub: %d skills, %v", len(all), err)
	}
	s := New(filepath.Join(t.TempDir(), "skills"))
	names := map[string][]string{}
	for _, sk := range all {
		if sk.Description == "" || !slices.Contains(Categories, sk.Category) {
			t.Errorf("%s lacks a description, or has the unknown category %q", sk.Name, sk.Category)
		}
		// What is taken from others says so, and carries their license.
		if sk.Source != "" {
			_, err := fs.Stat(skills.Hub, "hub/"+sk.Name+"/LICENSE")
			if err != nil || sk.License == "" || sk.Stars == 0 || !strings.HasPrefix(sk.Source, "https://github.com/") {
				t.Errorf("%s: source %q, license %q, %d stars, %v", sk.Name, sk.Source, sk.License, sk.Stars, err)
			}
		}
		if _, err := s.Save(sk.Content, ""); err != nil {
			t.Errorf("install %s: %v", sk.Name, err)
		}
		names[sk.Category] = append(names[sk.Category], sk.Name)
	}
	for category, list := range names {
		if _, err := s.Prompt(append(list, names["通用"]...)); err != nil {
			t.Errorf("%s together with the general ones: %v", category, err)
		}
	}
}

func TestRetriesWhenGitHubFails(t *testing.T) {
	asked, failures := 0, 2
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if asked++; asked <= failures {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte(`{"items":[]}`))
	}))
	defer srv.Close()
	g := NewGitHub()
	g.API, g.retry = srv.URL, time.Millisecond

	if _, err := g.Search(context.Background(), "a"); err != nil || asked != 3 {
		t.Errorf("after %d requests: %v", asked, err)
	}
	asked, failures = 0, 100
	if _, err := g.Search(context.Background(), "a"); err == nil || asked != 3 {
		t.Errorf("gave up after %d requests: %v", asked, err)
	}
}

func TestSearchGitHub(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case r.URL.Path != "/search/repositories" || q.Get("sort") != "stars":
			http.NotFound(w, r)
		case strings.HasPrefix(q.Get("q"), "小说 & 剧本 skill "):
			w.Write([]byte(`{"items":[
				{"full_name":"o/a","description":"d","stargazers_count":12,"license":{"spdx_id":"MIT"}},
				{"full_name":"o/b","description":null,"stargazers_count":11,"license":null},
				{"full_name":"o/c","stargazers_count":10,"license":{"spdx_id":"NOASSERTION"}}]}`))
		case strings.HasPrefix(q.Get("q"), "busy"):
			w.WriteHeader(http.StatusForbidden)
		default:
			w.WriteHeader(http.StatusUnprocessableEntity)
		}
	}))
	defer srv.Close()
	g := NewGitHub()
	g.API = srv.URL
	ctx := context.Background()

	got, err := g.Search(ctx, " 小说 & 剧本 ")
	want := []Repo{
		{"o/a", "https://github.com/o/a", "d", "MIT", 12},
		{"o/b", "https://github.com/o/b", "", "", 11},
		{"o/c", "https://github.com/o/c", "", "", 10},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("found %+v, %v", got, err)
	}
	for _, bad := range []string{" ", strings.Repeat("长", 101), "user:"} {
		if _, err := g.Search(ctx, bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("Search(%q): %v", bad, err)
		}
	}
	if _, err := g.Search(ctx, "busy"); err == nil || errors.Is(err, ErrInvalid) {
		t.Errorf("over the limit: %v", err)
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
