package server

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/corollad/cowrite/internal/workspace"
)

// desktopHeader carries the key the desktop app gave this process when
// starting it.
const desktopHeader = "X-Cowrite-Desktop"

type openedFolder struct {
	Path string `json:"path"`
	Name string `json:"name"`
}

// handleListOpened lists the folders opened from outside the workspace.
func (s *Server) handleListOpened(w http.ResponseWriter, r *http.Request) {
	out := []openedFolder{}
	for _, o := range s.ws.Opened() {
		if o.Dir {
			out = append(out, openedFolder{filepath.ToSlash(o.Path), filepath.Base(o.Path)})
		}
	}
	writeJSON(w, http.StatusOK, out)
}

type openedRequest struct {
	Path string `json:"path"`
}

// handleOpen starts editing a file or folder where it is.
//
// This reaches any text file on the machine, so it is not for the page:
// only the desktop app may call it, after the user picked the path in a
// system dialog.
func (s *Server) handleOpen(w http.ResponseWriter, r *http.Request) {
	key := s.cfg.DesktopKey
	if key == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get(desktopHeader)), []byte(key)) != 1 {
		s.fail(w, http.StatusForbidden, "只有桌面客户端可以打开其他位置的文件", nil)
		return
	}
	var req openedRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Path == "" {
		s.fail(w, http.StatusBadRequest, "invalid request body", err)
		return
	}
	o, id, err := s.ix.Open(req.Path)
	if err != nil {
		if errors.Is(err, workspace.ErrCannotOpen) {
			_, reason, _ := strings.Cut(err.Error(), workspace.ErrCannotOpen.Error()+": ")
			s.fail(w, http.StatusBadRequest, reason, err)
			return
		}
		s.fail(w, http.StatusInternalServerError, fmt.Sprintf("打开失败：%v", err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": filepath.ToSlash(o.Path), "dir": o.Dir, "postId": id})
}

// handleCloseOpened takes an opened folder off the list, leaving its files.
func (s *Server) handleCloseOpened(w http.ResponseWriter, r *http.Request) {
	var req openedRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.fail(w, http.StatusBadRequest, "invalid request body", err)
		return
	}
	if err := s.ix.Close(filepath.FromSlash(req.Path)); err != nil {
		s.fail(w, http.StatusInternalServerError, "关闭文件夹失败", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// maxImportBytes bounds one import as a whole.
const maxImportBytes = 512 << 20

const importPath = "/api/import"

// importPlan is the first part of an import upload. The files follow, in
// the order listed; part headers carry only a bare file name, so their
// paths are given here.
type importPlan struct {
	Name  string `json:"name"` // folder to create; empty to file each like a new post
	Files []struct {
		Path     string `json:"path"`
		Modified int64  `json:"modified"` // milliseconds
	} `json:"files"`
}

// handleImport copies uploaded files into the posts tree.
func (s *Server) handleImport(w http.ResponseWriter, r *http.Request) {
	broken := func(err error) {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			s.fail(w, http.StatusRequestEntityTooLarge, "内容太多，请分几次导入（一次上限 512MB）", err)
			return
		}
		s.fail(w, http.StatusBadRequest, "读取上传内容失败", err)
	}
	parts, err := r.MultipartReader()
	if err != nil {
		broken(err)
		return
	}
	var plan importPlan
	first, err := parts.NextPart()
	if err != nil {
		broken(err)
		return
	}
	if err := json.NewDecoder(io.LimitReader(first, 4<<20)).Decode(&plan); err != nil {
		broken(err)
		return
	}

	im, err := s.ws.NewImport(plan.Name)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "导入失败", err)
		return
	}
	defer im.Discard()
	for _, f := range plan.Files {
		part, err := parts.NextPart()
		if err != nil {
			broken(err)
			return
		}
		modified := time.Now()
		if f.Modified > 0 {
			modified = time.UnixMilli(f.Modified)
		}
		if err := im.Add(f.Path, modified, part); err != nil {
			broken(err)
			return
		}
	}

	entries, missing, err := im.Finish()
	posts := []postSummary{}
	for _, e := range entries {
		d, indexErr := s.indexed(e)
		if indexErr != nil {
			s.log.Warn("index imported post failed", "path", e.RelPath, "err", indexErr)
			continue
		}
		posts = append(posts, d.postSummary)
	}
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "导入失败", err)
		return
	}
	skipped := im.Skipped
	if skipped == nil {
		skipped = []workspace.SkippedFile{}
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"posts": posts, "images": im.Images, "skipped": skipped, "missingImages": missing,
	})
}
