package server

import (
	"bytes"
	"errors"
	"html"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/corollad/cowrite/internal/store"
	"github.com/corollad/cowrite/internal/workspace"
	"github.com/go-chi/chi/v5"
)

// maxImageBytes bounds one pasted image.
const maxImageBytes = 20 << 20

// imageDir is where pasted images go, relative to the post's directory, so
// the markdown refers to them by a path any other editor understands.
const imageDir = "images"

// pastedImageExts maps the formats accepted to their file extensions. SVG
// is left out: it can carry script.
var pastedImageExts = map[string]string{
	"image/png": ".png", "image/jpeg": ".jpg",
	"image/gif": ".gif", "image/webp": ".webp",
}

// postDir returns the directory a post's relative image paths start from.
func (s *Server) postDir(id string) (string, error) {
	p, err := s.db.GetPost(id)
	if err != nil {
		return "", err
	}
	return filepath.Dir(s.ws.Abs(p.Path)), nil
}

func (s *Server) failPostLookup(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrNotFound) {
		s.fail(w, http.StatusNotFound, "post not found", err)
		return
	}
	s.fail(w, http.StatusInternalServerError, "get post", err)
}

// handleUploadImage stores a pasted image beside the post and returns the
// relative path to write into the markdown.
func (s *Server) handleUploadImage(w http.ResponseWriter, r *http.Request) {
	p, err := s.db.GetPost(chi.URLParam(r, "id"))
	if err != nil {
		s.failPostLookup(w, err)
		return
	}
	file, _, err := r.FormFile("image")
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
	ref, err := s.savePostImage(p, data, r.FormValue("use") == "cover")
	if err != nil {
		if errors.Is(err, errUnsupportedImage) {
			s.fail(w, http.StatusBadRequest, err.Error(), nil)
			return
		}
		s.fail(w, http.StatusInternalServerError, "保存图片失败", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"path": ref})
}

var errUnsupportedImage = errors.New("只支持 PNG / JPEG / GIF / WebP 图片")

// savePostImage validates an image by content, stores it beside the post
// (or in cowrite's cover store for files opened from outside), and returns
// the reference path.
func (s *Server) savePostImage(p *store.Post, data []byte, asCover bool) (string, error) {
	// Judged by content: the declared type and name are only claims.
	ext, ok := pastedImageExts[http.DetectContentType(data)]
	if !ok {
		return "", errUnsupportedImage
	}

	// Named by content, so pasting the same image twice keeps one file and
	// a name can never belong to a different image.
	name := workspace.HashContent(data)[:16] + ext
	dest, ref := filepath.Join(filepath.Dir(s.ws.Abs(p.Path)), imageDir, name), imageDir+"/"+name
	if asCover && workspace.IsOutside(p.Path) {
		dest, ref = filepath.Join(s.coversDir(), name), keptCoverPrefix+name
	}
	if _, err := os.Stat(dest); err != nil {
		if err := workspace.WriteAtomic(dest, data, 0o644); err != nil {
			return "", err
		}
	}
	return ref, nil
}

// imageRoot returns the highest directory relative images (such as ../assets/)
// are allowed to resolve within for post p. Workspace posts stay inside posts/;
// files inside an opened folder stay inside that folder; single opened files
// stay inside their own directory.
func (s *Server) imageRoot(p *store.Post) string {
	abs := filepath.Clean(s.ws.Abs(p.Path))
	postDir := filepath.Dir(abs)
	if !workspace.IsOutside(p.Path) {
		return filepath.Clean(s.ws.PostsDir())
	}
	sep := string(os.PathSeparator)
	best := ""
	for _, o := range s.ws.Opened() {
		if !o.Dir {
			continue
		}
		root := filepath.Clean(o.Path)
		if abs == root || strings.HasPrefix(abs, root+sep) {
			if best == "" || len(root) < len(best) {
				best = root
			}
		}
	}
	if best != "" {
		return best
	}
	return postDir
}

// handleGetPostFile serves an image referenced by a post, for display in
// the app. Anything that is not an image stays private to the disk.
func (s *Server) handleGetPostFile(w http.ResponseWriter, r *http.Request) {
	p, err := s.db.GetPost(chi.URLParam(r, "id"))
	if err != nil {
		s.failPostLookup(w, err)
		return
	}
	dir := filepath.Dir(s.ws.Abs(p.Path))
	root := s.imageRoot(p)
	name := r.URL.Query().Get("p")
	if name == "" {
		_, name, _ = strings.Cut(r.URL.Path, "/files/")
	}
	data, ct, ok := s.readCoverIn(name, dir, root)
	// An unknown extension is taken for JPEG, which would let
	// through files such as the markdown itself.
	if mime.TypeByExtension(filepath.Ext(name)) == "" {
		ok = false
	}
	if !ok || !strings.HasPrefix(ct, "image/") {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", ct)
	// The preview is rebuilt on every edit; without this each keystroke
	// would fetch every image again.
	w.Header().Set("Cache-Control", "private, max-age=60")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

// linkLocalImages points images referenced by the post at the address this
// server serves them from. The app strips the prefix again before rich text
// is converted back to markdown.
func linkLocalImages(htmlStr, postID string) string {
	prefix := html.EscapeString("/api/posts/" + postID + "/files/")
	return imgSrcRe.ReplaceAllStringFunc(htmlStr, func(m string) string {
		sub := imgSrcRe.FindStringSubmatch(m)
		src := html.UnescapeString(sub[2])
		if src == "" || isRemoteImage(src) || strings.HasPrefix(src, "/api/posts/") {
			return m
		}
		if strings.Contains(src, "..") {
			return sub[1] + prefix + "?p=" + html.EscapeString(url.QueryEscape(src)) + sub[3]
		}
		return sub[1] + prefix + sub[2] + sub[3]
	})
}
