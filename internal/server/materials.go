package server

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/corollad/cowrite/internal/workspace"
	"github.com/go-chi/chi/v5"
)

// builtinMaterials holds the curated cover images shipped with cowrite.
//
//go:embed materials/*.jpg
var builtinMaterials embed.FS

// userMaterialPrefix distinguishes user-uploaded material IDs from built-in ones.
const userMaterialPrefix = "user:"

type presetMaterial struct {
	id, name, group string
}

var presetMaterials = []presetMaterial{
	{"study-morning.jpg", "晨光书桌", "人文与写作"},
	{"ink-mountain.jpg", "水墨远山", "人文与写作"},
	{"books-light.jpg", "窗边书架", "人文与写作"},
	{"mist-forest.jpg", "晨雾松林", "自然与风景"},
	{"ocean-horizon.jpg", "静谧海平线", "自然与风景"},
	{"alpine-dawn.jpg", "雪山破晓", "自然与风景"},
	{"minimal-workspace.jpg", "极简工位", "科技与职场"},
	{"abstract-waves.jpg", "流体光影", "科技与职场"},
	{"city-geometry.jpg", "现代建筑", "科技与职场"},
	{"warm-paper.jpg", "暖纸肌理", "简约纹理"},
	{"sage-botanical.jpg", "绿植光影", "简约纹理"},
	{"midnight-aurora.jpg", "静夜微光", "简约纹理"},
}

type materialInfo struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Group   string `json:"group"`
	Builtin bool   `json:"builtin,omitempty"`
	URL     string `json:"url"`
}

func (s *Server) materialsDir() string {
	return filepath.Join(s.ws.MetaDir(), "materials")
}

func materialURL(id string) string {
	return "/api/materials/" + url.PathEscape(id)
}

func (s *Server) listMaterials() ([]materialInfo, error) {
	out := make([]materialInfo, 0, len(presetMaterials))

	entries, err := os.ReadDir(s.materialsDir())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if !isMaterialExt(ext) {
			continue
		}
		id := userMaterialPrefix + e.Name()
		out = append(out, materialInfo{
			ID:    id,
			Name:  strings.TrimSuffix(e.Name(), filepath.Ext(e.Name())),
			Group: "我的素材",
			URL:   materialURL(id),
		})
	}

	for _, p := range presetMaterials {
		out = append(out, materialInfo{
			ID:      p.id,
			Name:    p.name,
			Group:   p.group,
			Builtin: true,
			URL:     materialURL(p.id),
		})
	}
	return out, nil
}

func isMaterialExt(ext string) bool {
	switch ext {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
		return true
	}
	return false
}

func (s *Server) readMaterial(id string) ([]byte, string, bool) {
	if name, ok := strings.CutPrefix(id, userMaterialPrefix); ok {
		if name == "" || name != filepath.Base(name) || strings.Contains(name, "..") || !isMaterialExt(strings.ToLower(filepath.Ext(name))) {
			return nil, "", false
		}
		data, err := os.ReadFile(filepath.Join(s.materialsDir(), name))
		if err != nil {
			return nil, "", false
		}
		ct := http.DetectContentType(data)
		if _, ok := pastedImageExts[ct]; !ok {
			return nil, "", false
		}
		return data, ct, true
	}
	for _, p := range presetMaterials {
		if p.id == id {
			data, err := builtinMaterials.ReadFile("materials/" + p.id)
			if err != nil {
				return nil, "", false
			}
			return data, http.DetectContentType(data), true
		}
	}
	return nil, "", false
}

func (s *Server) handleListMaterials(w http.ResponseWriter, r *http.Request) {
	list, err := s.listMaterials()
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "读取素材库失败", err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleGetMaterial(w http.ResponseWriter, r *http.Request) {
	id, err := url.PathUnescape(chi.URLParam(r, "id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	data, ct, ok := s.readMaterial(id)
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

func (s *Server) handleUploadMaterial(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(maxImageBytes); err != nil {
		s.fail(w, http.StatusBadRequest, "读取图片失败", err)
		return
	}
	file, header, err := r.FormFile("image")
	if err != nil {
		s.fail(w, http.StatusBadRequest, "读取图片失败", err)
		return
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, maxImageBytes+1))
	if err != nil {
		s.fail(w, http.StatusBadRequest, "读取图片失败", err)
		return
	}
	if len(data) > maxImageBytes {
		s.fail(w, http.StatusRequestEntityTooLarge, "图片太大（上限 20MB）", nil)
		return
	}
	ext, ok := pastedImageExts[http.DetectContentType(data)]
	if !ok {
		s.fail(w, http.StatusBadRequest, errUnsupportedImage.Error(), nil)
		return
	}

	dir := s.materialsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		s.fail(w, http.StatusInternalServerError, "保存素材失败", err)
		return
	}
	base := safeMaterialStem(header.Filename)
	name := base + ext
	dest := filepath.Join(dir, name)
	for i := 2; ; i++ {
		if _, err := os.Stat(dest); os.IsNotExist(err) {
			break
		}
		name = fmt.Sprintf("%s-%d%s", base, i, ext)
		dest = filepath.Join(dir, name)
	}
	if err := workspace.WriteAtomic(dest, data, 0o644); err != nil {
		s.fail(w, http.StatusInternalServerError, "保存素材失败", err)
		return
	}

	id := userMaterialPrefix + name
	writeJSON(w, http.StatusCreated, materialInfo{
		ID:    id,
		Name:  strings.TrimSuffix(name, ext),
		Group: "我的素材",
		URL:   materialURL(id),
	})
}

func (s *Server) handleDeleteMaterial(w http.ResponseWriter, r *http.Request) {
	id, err := url.PathUnescape(chi.URLParam(r, "id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	name, ok := strings.CutPrefix(id, userMaterialPrefix)
	if !ok {
		s.fail(w, http.StatusBadRequest, "自带的素材不能删除", nil)
		return
	}
	if name == "" || name != filepath.Base(name) || strings.Contains(name, "..") || !isMaterialExt(strings.ToLower(filepath.Ext(name))) {
		http.NotFound(w, r)
		return
	}
	if err := os.Remove(filepath.Join(s.materialsDir(), name)); err != nil && !os.IsNotExist(err) {
		s.fail(w, http.StatusInternalServerError, "删除素材失败", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleUseMaterialCover(w http.ResponseWriter, r *http.Request) {
	s.useMaterialForPost(w, r, true)
}

func (s *Server) handleUseMaterialImage(w http.ResponseWriter, r *http.Request) {
	s.useMaterialForPost(w, r, false)
}

func (s *Server) useMaterialForPost(w http.ResponseWriter, r *http.Request, asCover bool) {
	p, err := s.db.GetPost(chi.URLParam(r, "id"))
	if err != nil {
		s.failPostLookup(w, err)
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.ID) == "" {
		s.fail(w, http.StatusBadRequest, "invalid request body", err)
		return
	}
	data, _, ok := s.readMaterial(req.ID)
	if !ok {
		s.fail(w, http.StatusNotFound, "素材不存在", nil)
		return
	}
	ref, err := s.savePostImage(p, data, asCover)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "保存图片失败", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"path": ref})
}

func safeMaterialStem(orig string) string {
	base := filepath.Base(orig)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	var sb strings.Builder
	for _, r := range stem {
		switch {
		case r == '/' || r == '\\' || r == ':' || r == 0:
			sb.WriteRune('-')
		case unicode.IsControl(r):
		default:
			sb.WriteRune(r)
		}
	}
	clean := strings.Trim(strings.TrimSpace(sb.String()), ".")
	if clean == "" {
		clean = "cover"
	}
	if r := []rune(clean); len(r) > 40 {
		clean = string(r[:40])
	}
	return clean
}
