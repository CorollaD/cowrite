package server

import (
	"encoding/base64"
	"encoding/json"
	"html"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/corollad/cowrite/internal/render"
)

type renderRequest struct {
	Body    string `json:"body"`
	Profile string `json:"profile"`
	Theme   string `json:"theme"`
	// EmbedFor names the post whose local images are written into the HTML,
	// for output that leaves this machine through the clipboard.
	EmbedFor string `json:"embedFor"`
	// LinkFor names the post whose local images should load from this
	// server, for output shown inside the app.
	LinkFor string `json:"linkFor"`
}

type renderResponse struct {
	*render.Result
	// MissingImages lists local images that could not be embedded.
	MissingImages []string `json:"missingImages,omitempty"`
}

// handleRender converts markdown to HTML for a target.
//
// Rendering lives on the server so the preview and what gets published come
// from the same pipeline and cannot drift apart.
func (s *Server) handleRender(w http.ResponseWriter, r *http.Request) {
	var req renderRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.fail(w, http.StatusBadRequest, "invalid request body", err)
		return
	}

	profile := render.ProfilePreview
	switch req.Profile {
	case string(render.ProfileWeChat):
		profile = render.ProfileWeChat
	case string(render.ProfileGeneric):
		profile = render.ProfileGeneric
	case string(render.ProfileRich):
		profile = render.ProfileRich
	}

	res, err := s.renderer.Render(req.Body, profile, req.Theme)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "render markdown", err)
		return
	}
	out := renderResponse{Result: res}
	if req.EmbedFor != "" {
		p, err := s.db.GetPost(req.EmbedFor)
		if err != nil {
			s.fail(w, http.StatusNotFound, "post not found", err)
			return
		}
		res.HTML, out.MissingImages = embedLocalImagesIn(res.HTML,
			filepath.Dir(s.ws.Abs(p.Path)), s.imageRoot(p))
	}
	if req.LinkFor != "" {
		res.HTML = linkLocalImages(res.HTML, req.LinkFor)
	}
	writeJSON(w, http.StatusOK, out)
}

var imgSrcRe = regexp.MustCompile(`(<img\b[^>]*?\ssrc=")([^"]*)(")`)

// embedLocalImages replaces images stored beside the post with data URIs,
// and reports the ones it could not read.
func embedLocalImages(htmlStr, postDir string) (out string, missing []string) {
	return embedLocalImagesIn(htmlStr, postDir, postDir)
}

func embedLocalImagesIn(htmlStr, postDir, rootDir string) (out string, missing []string) {
	out = imgSrcRe.ReplaceAllStringFunc(htmlStr, func(m string) string {
		sub := imgSrcRe.FindStringSubmatch(m)
		src := html.UnescapeString(sub[2])
		if isRemoteImage(src) {
			return m
		}
		data, ct, ok := readLocalImageIn(src, postDir, rootDir)
		if !ok || !strings.HasPrefix(ct, "image/") {
			if dec, err := url.PathUnescape(src); err == nil {
				src = dec
			}
			missing = append(missing, src)
			return m
		}
		return sub[1] + "data:" + ct + ";base64," +
			base64.StdEncoding.EncodeToString(data) + sub[3]
	})
	return out, missing
}

type toMarkdownRequest struct {
	HTML string `json:"html"`
}

// handleToMarkdown converts rich-text edits back to markdown, so the file
// on disk stays markdown whichever mode the author used.
func (s *Server) handleToMarkdown(w http.ResponseWriter, r *http.Request) {
	var req toMarkdownRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.fail(w, http.StatusBadRequest, "invalid request body", err)
		return
	}
	md, err := render.ToMarkdown(req.HTML)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "convert to markdown", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"markdown": md})
}

func (s *Server) handleListThemes(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, render.Themes())
}
