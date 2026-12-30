package server

import (
	"context"
	_ "embed"
	"encoding/json"
	"net/http"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/corollad/cowrite/internal/workspace"
	"github.com/go-chi/chi/v5"
)

//go:embed welcome.md
var welcomeDoc string

const settingWelcomed = "workspace.welcomed"

// SeedWelcome writes a starter document once for a brand-new empty workspace
// so first-time users immediately see cowrite's writing, AI and publish flow.
func (s *Server) SeedWelcome() {
	if welcomed, err := s.db.GetSetting(settingWelcomed); err != nil || welcomed != "" {
		return
	}
	posts, err := s.db.ListPosts()
	if err != nil {
		return
	}
	// Mark welcomed even when the workspace already has posts so deleting all
	// posts later never resurrects the starter guide.
	if err := s.db.SetSetting(settingWelcomed, "1"); err != nil {
		s.log.Warn("mark workspace welcomed failed", "err", err)
	}
	if len(posts) > 0 {
		return
	}
	post := &workspace.Post{
		Meta: workspace.Meta{Title: workspace.DeriveTitle(welcomeDoc)},
		Body: welcomeDoc,
	}
	if _, err := s.createIn("", post); err != nil {
		s.log.Warn("seed welcome post failed", "err", err)
	}
}

// handleRevealPost highlights the post's file in the OS file manager.
func (s *Server) handleRevealPost(w http.ResponseWriter, r *http.Request) {
	p, err := s.db.GetPost(chi.URLParam(r, "id"))
	if err != nil {
		s.failPostLookup(w, err)
		return
	}
	abs := s.ws.Abs(p.Path)
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", "-R", abs)
	case "windows":
		cmd = exec.Command("explorer", "/select,"+filepath.FromSlash(abs))
	default:
		cmd = exec.Command("xdg-open", filepath.Dir(abs))
	}
	if err := cmd.Start(); err != nil {
		s.fail(w, http.StatusInternalServerError, "无法打开文件所在目录", err)
		return
	}
	go func() { _ = cmd.Wait() }()
	writeJSON(w, http.StatusOK, map[string]string{"path": abs})
}

const releaseAPIURL = "https://api.github.com/repos/CorollaD/cowrite/releases/latest"
const releaseCheckTTL = 6 * time.Hour

type releaseCache struct {
	mu      sync.Mutex
	checked time.Time
	latest  string
	url     string
}

type versionResponse struct {
	Version         string `json:"version"`
	Latest          string `json:"latest,omitempty"`
	URL             string `json:"url,omitempty"`
	UpdateAvailable bool   `json:"updateAvailable"`
}

func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request) {
	cur := strings.TrimSpace(s.cfg.Version)
	if cur == "" {
		cur = "dev"
	}
	out := versionResponse{Version: cur}
	if r.URL.Query().Get("check") == "1" {
		latest, relURL := s.latestRelease(r.Context())
		out.Latest = latest
		out.URL = relURL
		out.UpdateAvailable = isNewerVersion(cur, latest)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) latestRelease(ctx context.Context) (string, string) {
	s.releases.mu.Lock()
	if !s.releases.checked.IsZero() && time.Since(s.releases.checked) < releaseCheckTTL {
		latest, relURL := s.releases.latest, s.releases.url
		s.releases.mu.Unlock()
		return latest, relURL
	}
	s.releases.mu.Unlock()

	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, releaseAPIURL, nil)
	if err != nil {
		return "", ""
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "cowrite")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", ""
	}
	var payload struct {
		TagName string `json:"tag_name"`
		HTMLURL string `json:"html_url"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", ""
	}
	s.releases.mu.Lock()
	s.releases.checked = time.Now()
	s.releases.latest = strings.TrimSpace(payload.TagName)
	s.releases.url = strings.TrimSpace(payload.HTMLURL)
	latest, relURL := s.releases.latest, s.releases.url
	s.releases.mu.Unlock()
	return latest, relURL
}

// isNewerVersion reports whether latest is a strictly newer semver than current.
// "dev" builds never prompt for an upgrade.
func isNewerVersion(current, latest string) bool {
	c, ok1 := parseSemver(current)
	l, ok2 := parseSemver(latest)
	if !ok1 || !ok2 {
		return false
	}
	for i := range 3 {
		if l[i] != c[i] {
			return l[i] > c[i]
		}
	}
	return false
}

func parseSemver(v string) ([3]int, bool) {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if v == "" {
		return [3]int{}, false
	}
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return [3]int{}, false
	}
	var out [3]int
	for i := range 3 {
		n, err := strconv.Atoi(parts[i])
		if err != nil || n < 0 {
			return [3]int{}, false
		}
		out[i] = n
	}
	return out, true
}
