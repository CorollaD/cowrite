// Package skill keeps writing instructions in the SKILL.md format that
// other AI tools use: a folder per skill, holding markdown with a name and a
// description in its front matter.
//
// A skill here is only text for the model. Scripts and other files in the
// folder are never run or read.
package skill

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/corollad/cowrite/internal/workspace"
	"gopkg.in/yaml.v3"
)

const (
	fileName = "SKILL.md"
	// maxPrompt bounds what all active skills add to every request.
	maxPrompt = 24000
)

type Skill struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Category    string `json:"category,omitempty"`
	Content     string `json:"content"` // the whole file
	Error       string `json:"error,omitempty"`
	// Where one of the hub's skills comes from. Stars is what the repository
	// had when it was added, and Adapted says it is not the original text.
	Source  string `json:"source,omitempty"`
	License string `json:"license,omitempty"`
	Stars   int    `json:"stars,omitempty"`
	Adapted bool   `json:"adapted,omitempty"`
	body    string
}

// Body is the instructions, without the front matter.
func (s Skill) Body() string { return s.body }

type Store struct{ dir string }

func New(dir string) *Store { return &Store{dir: dir} }

func (s *Store) Dir() string { return s.dir }

var validName = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N}_-]{0,63}$`)

// ErrInvalid marks a problem with what the user wrote.
var ErrInvalid = errors.New("invalid skill")

// Parse reads a SKILL.md.
func Parse(content string) (Skill, error) {
	sk := Skill{Content: content}
	text := strings.ReplaceAll(strings.TrimPrefix(content, "\ufeff"), "\r\n", "\n")
	rest, ok := strings.CutPrefix(text, "---\n")
	head, body, closed := strings.Cut(rest, "\n---")
	if !ok || !closed {
		return sk, fmt.Errorf("%w: 开头要有 --- 包起来的 name 和 description", ErrInvalid)
	}
	var meta struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
		License     any    `yaml:"license"`
		Metadata    any    `yaml:"metadata"`
	}
	if err := yaml.Unmarshal([]byte(head), &meta); err != nil {
		return sk, fmt.Errorf("%w: 开头的 YAML 读不懂：%v", ErrInvalid, err)
	}
	sk.Name, sk.Description = meta.Name, strings.TrimSpace(meta.Description)
	// Others put all kinds of things here, which must not make a skill
	// unreadable.
	sk.License, _ = meta.License.(string)
	if m, ok := meta.Metadata.(map[string]any); ok {
		sk.Category, _ = m["category"].(string)
		sk.Source, _ = m["source"].(string)
		sk.Stars, _ = m["stars"].(int)
		sk.Adapted, _ = m["adapted"].(bool)
	}
	if _, after, ok := strings.Cut(body, "\n"); ok {
		sk.body = strings.TrimSpace(after)
	}
	if !validName.MatchString(sk.Name) {
		return sk, fmt.Errorf("%w: name 只能用文字、数字、- 和 _，最长 64 个字", ErrInvalid)
	}
	if sk.body == "" {
		return sk, fmt.Errorf("%w: 正文是空的", ErrInvalid)
	}
	if utf8.RuneCountInString(sk.body) > maxPrompt {
		return sk, fmt.Errorf("%w: 正文超过 %d 字", ErrInvalid, maxPrompt)
	}
	return sk, nil
}

// List returns every skill, by folder name. One that cannot be read is
// listed with its error rather than hidden.
func (s *Store) List() ([]Skill, error) {
	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, os.ErrNotExist) {
		return []Skill{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list skills: %w", err)
	}
	out := []Skill{}
	for _, e := range entries {
		if !validName.MatchString(e.Name()) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.dir, e.Name(), fileName))
		if err != nil {
			continue // not a skill folder
		}
		sk, err := Parse(string(data))
		if err == nil && sk.Name != e.Name() {
			err = fmt.Errorf("name 是 %s，和文件夹名不一致", sk.Name)
		}
		if err != nil {
			sk.Error = err.Error()
		}
		sk.Name = e.Name() // what the other calls find it by
		out = append(out, sk)
	}
	return out, nil
}

// Save writes a skill. replaces names the one being edited, or is empty for
// a new one, which may not take the name of an existing skill.
func (s *Store) Save(content, replaces string) (Skill, error) {
	sk, err := Parse(content)
	if err != nil {
		return sk, err
	}
	dir := filepath.Join(s.dir, sk.Name)
	if sk.Name != replaces {
		// The folder alone may be what a deleted skill left behind.
		if _, err := os.Stat(filepath.Join(dir, fileName)); err == nil {
			return sk, fmt.Errorf("%w: 已经有一个叫 %s 的 Skill", ErrInvalid, sk.Name)
		}
		if replaces != "" {
			// Renamed: move the folder, keeping any other files in it.
			if !validName.MatchString(replaces) {
				return sk, fmt.Errorf("%w: 名称不对", ErrInvalid)
			}
			if err := os.Rename(filepath.Join(s.dir, replaces), dir); err != nil {
				return sk, fmt.Errorf("rename skill: %w", err)
			}
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return sk, fmt.Errorf("create skill folder: %w", err)
	}
	if err := workspace.WriteAtomic(filepath.Join(dir, fileName), []byte(content), 0o644); err != nil {
		return sk, fmt.Errorf("write skill: %w", err)
	}
	return sk, nil
}

// Delete removes a skill's SKILL.md, and its folder if that leaves it empty.
func (s *Store) Delete(name string) error {
	if !validName.MatchString(name) {
		return fmt.Errorf("%w: 名称不对", ErrInvalid)
	}
	dir := filepath.Join(s.dir, name)
	if err := os.Remove(filepath.Join(dir, fileName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("delete skill: %w", err)
	}
	_ = os.Remove(dir) // refused when the person keeps other files there
	return nil
}

// Prompt returns the instructions of the enabled skills, ready to follow a
// command's own system prompt, or "" when there are none.
func (s *Store) Prompt(enabled []string) (string, error) {
	all, err := s.List()
	if err != nil {
		return "", err
	}
	var sb strings.Builder
	for _, sk := range all {
		if sk.Error != "" || !slices.Contains(enabled, sk.Name) {
			continue
		}
		fmt.Fprintf(&sb, "\n\n## %s\n\n%s", sk.Name, sk.body)
	}
	if sb.Len() == 0 {
		return "", nil
	}
	if utf8.RuneCountInString(sb.String()) > maxPrompt {
		return "", fmt.Errorf("启用的 Skill 加起来超过 %d 字，请在设置里关掉几个", maxPrompt)
	}
	return "\n\n用户设定了下面的写作规范，适用于当前任务的部分都要遵守。" +
		"任务对输出格式的要求（例如只输出正文）仍然优先。" + sb.String(), nil
}
