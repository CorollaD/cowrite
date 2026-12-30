package server

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/corollad/cowrite/internal/workspace"
)

// The templates that come with the app, in a folder for each group. A file of
// the same name in the workspace's templates folder takes the place of one, so
// no two groups may use the same name.
//
//go:embed templates/*/*.md
var builtinTemplates embed.FS

// templateGroups are the folders of builtinTemplates, in the order shown.
var templateGroups = []string{"文章", "工作", "写书", "小说与剧本", "学术", "法律文书"}

type templateInfo struct {
	Name    string `json:"name"`
	Builtin bool   `json:"builtin,omitempty"`
	// Group is the kind of writing a built-in one is for.
	Group string `json:"group,omitempty"`
}

func (s *Server) templatesDir() string { return filepath.Join(s.cfg.Workspace, "templates") }

func (s *Server) listTemplates() ([]templateInfo, error) {
	out := []templateInfo{}
	entries, err := os.ReadDir(s.templatesDir())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".md")
		if ok && e.Type().IsRegular() && !strings.HasPrefix(name, ".") {
			out = append(out, templateInfo{Name: name})
		}
	}
	for _, group := range templateGroups {
		builtin, err := builtinTemplates.ReadDir("templates/" + group)
		if err != nil {
			return nil, err
		}
		for _, e := range builtin {
			name := strings.TrimSuffix(e.Name(), ".md")
			if !slices.ContainsFunc(out, func(t templateInfo) bool { return t.Name == name }) {
				out = append(out, templateInfo{Name: name, Builtin: true, Group: group})
			}
		}
	}
	return out, nil
}

func (s *Server) handleListTemplates(w http.ResponseWriter, r *http.Request) {
	list, err := s.listTemplates()
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "读取模板失败", err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handlePreviewTemplate(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" {
		s.fail(w, http.StatusBadRequest, "invalid request body", nil)
		return
	}
	post, err := s.fromTemplate(name, time.Now())
	if err != nil {
		s.failUser(w, "读取模板失败", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"name":  name,
		"title": post.Meta.Title,
		"body":  post.Body,
	})
}

// fromTemplate makes a post from a template, with today's date filled in.
func (s *Server) fromTemplate(name string, now time.Time) (*workspace.Post, error) {
	list, err := s.listTemplates()
	if err != nil {
		return nil, err
	}
	// Looked up in the list, so a name cannot lead to some other file.
	i := slices.IndexFunc(list, func(t templateInfo) bool { return t.Name == name })
	if i < 0 {
		return nil, workspace.Invalid("没有叫「%s」的模板", name)
	}
	var data []byte
	if list[i].Builtin {
		data, err = builtinTemplates.ReadFile("templates/" + list[i].Group + "/" + name + ".md")
	} else {
		data, err = os.ReadFile(filepath.Join(s.templatesDir(), name+".md"))
	}
	if err != nil {
		return nil, err
	}
	text := strings.ReplaceAll(string(data), "{{date}}", now.Format("2006-01-02"))
	post, err := workspace.ParsePost([]byte(text))
	if err != nil {
		return nil, workspace.Invalid("模板「%s」开头的 front matter 有错误", name)
	}
	// The new post is one of its own.
	post.Meta.ID, post.Meta.Created, post.Meta.Updated = "", time.Time{}, time.Time{}
	post.Meta.Title = workspace.DeriveTitle(post.Body)
	return post, nil
}

type templateRequest struct {
	Name string   `json:"name"`
	Body string   `json:"body"`
	Tags []string `json:"tags"`
}

func (s *Server) handleSaveTemplate(w http.ResponseWriter, r *http.Request) {
	var req templateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.fail(w, http.StatusBadRequest, "invalid request body", err)
		return
	}
	name, err := workspace.CleanName(req.Name)
	if err != nil {
		s.failUser(w, "保存模板失败", err)
		return
	}
	path := filepath.Join(s.templatesDir(), name+".md")
	if _, err := os.Stat(path); err == nil {
		s.fail(w, http.StatusConflict, fmt.Sprintf("已经有叫「%s」的模板", name), nil)
		return
	}
	body := req.Body
	if len(req.Tags) > 0 {
		tags, _ := json.Marshal(req.Tags) // JSON is YAML too
		body = "---\ntags: " + string(tags) + "\n---\n\n" + body
	}
	if err := workspace.WriteAtomic(path, []byte(body), 0o644); err != nil {
		s.fail(w, http.StatusInternalServerError, "保存模板失败", err)
		return
	}
	writeJSON(w, http.StatusCreated, templateInfo{Name: name})
}

// handleDeleteTemplate moves one of the user's templates to the trash.
func (s *Server) handleDeleteTemplate(w http.ResponseWriter, r *http.Request) {
	var req templateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.fail(w, http.StatusBadRequest, "invalid request body", err)
		return
	}
	list, err := s.listTemplates()
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "读取模板失败", err)
		return
	}
	if !slices.Contains(list, templateInfo{Name: req.Name}) {
		s.fail(w, http.StatusBadRequest, "自带的模板不能删除", nil)
		return
	}
	if _, err := s.ws.Trash(filepath.Join(s.templatesDir(), req.Name+".md"), "模板："+req.Name); err != nil {
		s.failUser(w, "删除模板失败", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
