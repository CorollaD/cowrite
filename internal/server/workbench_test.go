package server

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/corollad/cowrite/internal/render"
	"github.com/corollad/cowrite/internal/workspace"
)

func TestParentRelativeImages(t *testing.T) {
	e := newTestEnv(t)
	img := picture(t, 16)

	// Place an image in posts/assets/shared.png and a post in posts/blog/article.md.
	sharedDir := filepath.Join(e.ws.PostsDir(), "assets")
	if err := os.MkdirAll(sharedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sharedDir, "shared.png"), img, 0o644); err != nil {
		t.Fatal(err)
	}
	// Secret image outside posts/ must remain unreachable.
	if err := os.WriteFile(filepath.Join(e.ws.Root, "secret.png"), img, 0o644); err != nil {
		t.Fatal(err)
	}

	e.write("posts/blog/article.md", "# 相对路径图\n\n![](../assets/shared.png)\n")
	e.sync()
	id := e.items()["相对路径图"].ID

	// linkLocalImages rewrites ../ into query param so browsers don't normalize it away.
	linked := linkLocalImages(`<p><img src="../assets/shared.png"></p>`, id)
	if !strings.Contains(linked, "/api/posts/"+id+"/files/?p=") {
		t.Fatalf("expected ?p= rewrite, got %s", linked)
	}

	// Serving ../assets/shared.png via ?p= succeeds.
	rec := e.do("GET", "/api/posts/"+id+"/files/?p="+url.QueryEscape("../assets/shared.png"), nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for sibling image inside posts/, got %d", rec.Code)
	}

	// Attempting to escape above posts/ is denied.
	esc := e.do("GET", "/api/posts/"+id+"/files/?p="+url.QueryEscape("../../secret.png"), nil, nil)
	if esc.Code != http.StatusNotFound {
		t.Fatalf("expected 404 when escaping posts/, got %d", esc.Code)
	}

	// Opened folder allows ../ within the opened folder root, not above it.
	extRoot := t.TempDir()
	extRepo := filepath.Join(extRoot, "repo")
	if err := os.MkdirAll(filepath.Join(extRepo, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(extRepo, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extRepo, "assets", "arch.png"), img, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extRoot, "outside.png"), img, 0o644); err != nil {
		t.Fatal(err)
	}
	docPath := filepath.Join(extRepo, "docs", "guide.md")
	if err := os.WriteFile(docPath, []byte("# Guide\n\n![](../assets/arch.png)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.srv.ix.Open(extRepo); err != nil {
		t.Fatal(err)
	}
	all, err := e.srv.db.ListPosts()
	if err != nil {
		t.Fatal(err)
	}
	var extID string
	for _, p := range all {
		if workspace.IsOutside(p.Path) {
			extID = p.ID
		}
	}
	if extID == "" {
		t.Fatal("expected opened post to be indexed")
	}

	rec2 := e.do("GET", "/api/posts/"+extID+"/files/?p="+url.QueryEscape("../assets/arch.png"), nil, nil)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 inside opened folder, got %d", rec2.Code)
	}
	esc2 := e.do("GET", "/api/posts/"+extID+"/files/?p="+url.QueryEscape("../../outside.png"), nil, nil)
	if esc2.Code != http.StatusNotFound {
		t.Fatalf("expected 404 escaping opened folder, got %d", esc2.Code)
	}
}

func TestUseMaterialImageAndTemplatePreview(t *testing.T) {
	e := newTestEnv(t)
	e.write("posts/demo.md", "# Demo\n\nHello.\n")
	e.sync()
	id := e.items()["Demo"].ID

	// Insert built-in material into body images/.
	rec := e.do("POST", "/api/posts/"+id+"/images/material", map[string]string{"id": "study-morning.jpg"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	res := decode[map[string]string](t, rec)
	if !strings.HasPrefix(res["path"], "images/") {
		t.Fatalf("expected images/ path, got %q", res["path"])
	}

	// Template preview endpoint returns body content.
	tRec := e.do("GET", "/api/templates/preview?name="+url.QueryEscape("简历"), nil, nil)
	if tRec.Code != http.StatusOK {
		t.Fatalf("expected 200 template preview, got %d: %s", tRec.Code, tRec.Body.String())
	}
	prev := decode[map[string]string](t, tRec)
	if prev["body"] == "" {
		t.Fatal("expected non-empty template preview body")
	}
}

func TestWelcomeSeedAndVersionCompare(t *testing.T) {
	e := newTestEnv(t)
	e.srv.SeedWelcome()
	posts, err := e.srv.db.ListPosts()
	if err != nil || len(posts) != 1 {
		t.Fatalf("expected 1 welcome post, got %d (%v)", len(posts), err)
	}
	if !strings.Contains(posts[0].Title, "欢迎使用 cowrite") {
		t.Fatalf("unexpected welcome title: %q", posts[0].Title)
	}
	// Deleting and calling SeedWelcome again must not recreate it.
	if err := os.Remove(e.ws.Abs(posts[0].Path)); err != nil {
		t.Fatal(err)
	}
	e.sync()
	e.srv.SeedWelcome()
	posts2, _ := e.srv.db.ListPosts()
	if len(posts2) != 0 {
		t.Fatalf("welcome post should not be recreated after deletion, got %d", len(posts2))
	}

	// Semver comparisons.
	if !isNewerVersion("0.9.0", "v0.10.0") {
		t.Fatal("expected v0.10.0 > 0.9.0")
	}
	if isNewerVersion("0.9.0", "v0.9.0") {
		t.Fatal("same version should not be newer")
	}
	if isNewerVersion("dev", "v1.0.0") {
		t.Fatal("dev builds should not prompt upgrade")
	}

	// Clean document theme is registered.
	if _, ok := render.FindTheme("clean"); !ok {
		t.Fatal("expected clean theme to be registered")
	}
}
