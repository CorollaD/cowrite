package skill

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"
)

// Hub returns the skills in fsys, laid out as <dir>/<name>/SKILL.md.
func Hub(fsys fs.FS, dir string) ([]Skill, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("read skill hub: %w", err)
	}
	var out []Skill
	for _, e := range entries {
		data, err := fs.ReadFile(fsys, path.Join(dir, e.Name(), fileName))
		if err != nil {
			return nil, fmt.Errorf("read skill hub: %w", err)
		}
		sk, err := Parse(string(data))
		if err != nil {
			return nil, fmt.Errorf("skill hub: %s: %w", e.Name(), err)
		}
		out = append(out, sk)
	}
	// General skills before the ones for a particular kind of article.
	slices.SortStableFunc(out, func(a, b Skill) int {
		return strings.Compare(b.Category, a.Category)
	})
	return out, nil
}

// GitHub finds skills in public repositories. Whatever link it is given, it
// only ever contacts these two addresses.
type GitHub struct {
	API, Raw string
	client   *http.Client
}

func NewGitHub() GitHub {
	return GitHub{
		API: "https://api.github.com", Raw: "https://raw.githubusercontent.com",
		client: &http.Client{
			Timeout: 30 * time.Second,
			// A renamed repository redirects within the same host.
			CheckRedirect: func(r *http.Request, via []*http.Request) error {
				if r.URL.Host != via[0].URL.Host || r.URL.Scheme != via[0].URL.Scheme || len(via) > 5 {
					return errors.New("redirected elsewhere")
				}
				return nil
			},
		},
	}
}

// Choice is one of several skills in a repository.
type Choice struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

const (
	maxSkillFile = 256 << 10
	maxTree      = 20 << 20
)

type location struct{ owner, repo, ref, path string }

var errLink = fmt.Errorf("%w: 请粘贴 GitHub 上的仓库、文件夹或 SKILL.md 链接", ErrInvalid)

func parseLink(link string) (location, error) {
	link = strings.TrimSpace(link)
	if !strings.Contains(link, "://") {
		if !strings.HasPrefix(link, "github.com/") && !strings.HasPrefix(link, "raw.githubusercontent.com/") {
			link = "github.com/" + link // owner/repo
		}
		link = "https://" + link
	}
	u, err := url.Parse(link)
	if err != nil {
		return location{}, errLink
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 2 || slices.ContainsFunc(parts, func(p string) bool { return p == "" || p == "." || p == ".." }) {
		return location{}, errLink
	}
	loc := location{owner: parts[0], repo: strings.TrimSuffix(parts[1], ".git"), ref: "HEAD"}
	rest := parts[2:]
	switch strings.ToLower(u.Hostname()) {
	case "github.com", "www.github.com":
		if len(rest) == 0 {
			return loc, nil
		}
		if len(rest) < 2 || (rest[0] != "tree" && rest[0] != "blob") {
			return location{}, errLink
		}
		loc.ref, loc.path = rest[1], strings.Join(rest[2:], "/")
	case "raw.githubusercontent.com":
		if len(rest) > 3 && rest[0] == "refs" && rest[1] == "heads" {
			rest = rest[2:]
		}
		if len(rest) < 2 {
			return location{}, errLink
		}
		loc.ref, loc.path = rest[0], strings.Join(rest[1:], "/")
	default:
		return location{}, errLink
	}
	if strings.HasSuffix(strings.ToLower(loc.path), ".md") && path.Base(loc.path) != fileName {
		return location{}, fmt.Errorf("%w: 链接指向的不是 SKILL.md", ErrInvalid)
	}
	return loc, nil
}

// Find follows a link to a skill. If it leads to several, it returns them to
// choose from instead.
func (g GitHub) Find(ctx context.Context, link string) (*Skill, []Choice, error) {
	loc, err := parseLink(link)
	if err != nil {
		return nil, nil, err
	}
	if path.Base(loc.path) == fileName {
		sk, err := g.fetch(ctx, loc)
		return sk, nil, err
	}

	data, err := g.get(ctx, fmt.Sprintf("%s/repos/%s/%s/git/trees/%s?recursive=1", g.API,
		url.PathEscape(loc.owner), url.PathEscape(loc.repo), url.PathEscape(loc.ref)), maxTree)
	if err != nil {
		return nil, nil, err
	}
	var tree struct {
		Tree []struct{ Path, Type string }
	}
	if err := json.Unmarshal(data, &tree); err != nil {
		return nil, nil, fmt.Errorf("read GitHub reply: %w", err)
	}
	var found []location
	for _, f := range tree.Tree {
		inside := loc.path == "" || strings.HasPrefix(f.Path, loc.path+"/")
		if f.Type == "blob" && inside && path.Base(f.Path) == fileName {
			found = append(found, location{loc.owner, loc.repo, loc.ref, f.Path})
		}
	}
	switch len(found) {
	case 0:
		return nil, nil, fmt.Errorf("%w: 这里没有找到 SKILL.md", ErrInvalid)
	case 1:
		sk, err := g.fetch(ctx, found[0])
		return sk, nil, err
	}
	choices := make([]Choice, 0, len(found))
	for _, f := range found {
		name := path.Base(path.Dir(f.path))
		if name == "." {
			name = f.repo
		}
		choices = append(choices, Choice{name, "https://github.com/" + escapePath(path.Join(f.owner, f.repo, "blob", f.ref, f.path))})
	}
	return nil, choices, nil
}

func (g GitHub) fetch(ctx context.Context, loc location) (*Skill, error) {
	data, err := g.get(ctx, g.Raw+"/"+escapePath(path.Join(loc.owner, loc.repo, loc.ref, loc.path)), maxSkillFile)
	if err != nil {
		return nil, err
	}
	sk, err := Parse(string(data))
	if err != nil {
		return nil, err
	}
	return &sk, nil
}

func escapePath(p string) string {
	parts := strings.Split(p, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return strings.Join(parts, "/")
}

func (g GitHub) get(ctx context.Context, address string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, errLink
	}
	req.Header.Set("User-Agent", "cowrite")
	res, err := g.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连不上 GitHub，检查网络后再试：%w", err)
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, fmt.Errorf("%w: GitHub 上没有这个地址，私有仓库也读不到", ErrInvalid)
	case http.StatusForbidden, http.StatusTooManyRequests:
		return nil, errors.New("GitHub 暂时限制了访问次数，过一会儿再试，或直接粘贴 SKILL.md 的链接")
	default:
		return nil, fmt.Errorf("GitHub 返回了 %s", res.Status)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("从 GitHub 下载时中断：%w", err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w: 文件太大", ErrInvalid)
	}
	return data, nil
}
