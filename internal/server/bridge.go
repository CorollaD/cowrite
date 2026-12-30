package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/corollad/cowrite/internal/publish/bridge"
	"github.com/corollad/cowrite/internal/publish/browser"
	"github.com/corollad/cowrite/internal/render"
	"github.com/corollad/cowrite/internal/store"
	"github.com/corollad/cowrite/internal/workspace"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// extensionPlatforms are the targets reached through the companion
// extension, for platforms with no usable write API, in display order.
var extensionPlatforms = []extensionPlatform{
	{"zhihu", "知乎"},
	{"juejin", "掘金"},
	{"wechat", "公众号"},
}

type extensionPlatform struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// markdownPlatforms take the markdown source; the rest take rendered HTML.
var markdownPlatforms = map[string]bool{"juejin": true}

// maxSentImages bounds what images come to in one job: Chrome limits what an
// extension can hand to a page to 64 MB, and they are sent as text.
const maxSentImages = 40 << 20

// imagesToSend takes the local images out of an article's markdown, for the
// platform to upload: it returns the markdown with a ref in place of each
// address, the images, and the names of those that cannot be sent.
func imagesToSend(body, postDir string) (template string, images []bridge.Image, missing []string) {
	return imagesToSendIn(body, postDir, postDir)
}

func imagesToSendIn(body, postDir, rootDir string) (template string, images []bridge.Image, missing []string) {
	refs := map[string]string{} // by address
	size := 0
	template = workspace.EditImages(body, func(src string) string {
		if isRemoteImage(src) {
			return src
		}
		if ref, ok := refs[src]; ok {
			return ref
		}
		name := src
		if dec, err := url.PathUnescape(src); err == nil {
			name = dec
		}
		data, ct, ok := readLocalImageIn(src, postDir, rootDir)
		if !ok || !strings.HasPrefix(ct, "image/") || size+len(data) > maxSentImages {
			missing = append(missing, name)
			refs[src] = src
			return src
		}
		size += len(data)
		refs[src] = fmt.Sprintf("cowrite-image-%04d", len(images)+1)
		images = append(images, bridge.Image{Ref: refs[src], Src: src, Name: name, Type: ct, Data: data})
		return refs[src]
	})
	return template, images, missing
}

func (s *Server) handleBridgeStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"connected": s.bridge.Connected(),
		// The pairing token is shown so the user can copy it into the
		// extension. It never leaves this machine.
		"token":     s.bridge.Token(),
		"platforms": extensionPlatforms,
		// The browser cowrite can drive by itself, and what for.
		"browser":          browser.Name(),
		"browserPlatforms": browser.Platforms,
	})
}

type extPublishRequest struct {
	Platform string `json:"platform"`
	Theme    string `json:"theme"`
}

// handlePublishExtension renders a post and hands it to the extension,
// which fills the platform's own editor.
func (s *Server) handlePublishExtension(w http.ResponseWriter, r *http.Request) {
	postID := chi.URLParam(r, "id")
	p, err := s.db.GetPost(postID)
	if err != nil {
		s.fail(w, http.StatusNotFound, "post not found", err)
		return
	}

	var req extPublishRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.fail(w, http.StatusBadRequest, "invalid request body", err)
		return
	}
	if !slices.ContainsFunc(extensionPlatforms, func(p extensionPlatform) bool {
		return p.ID == req.Platform
	}) {
		s.fail(w, http.StatusBadRequest, "不支持的平台", nil)
		return
	}
	if !s.bridge.Connected() {
		s.fail(w, http.StatusBadRequest,
			"浏览器扩展未连接：请先安装扩展并填入配对码", nil)
		return
	}

	entry, err := s.ws.Load(s.ws.Abs(p.Path))
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "read post file", err)
		return
	}

	job := bridge.Request{
		ID:       uuid.NewString(),
		Platform: req.Platform,
		Title:    entry.Post.Meta.Title,
		Markdown: entry.Post.Body,
	}
	// The platform cannot reach files on this machine, so images go along.
	// left are the ones that do not make it.
	postDir := filepath.Dir(s.ws.Abs(p.Path))
	rootDir := s.imageRoot(p)
	var left []string
	if markdownPlatforms[req.Platform] {
		job.Template, job.Images, left = imagesToSendIn(entry.Post.Body, postDir, rootDir)
	} else {
		// Generic HTML rather than the WeChat profile: these editors accept
		// ordinary semantic markup and apply their own styling.
		rendered, err := s.renderer.Render(entry.Post.Body, render.ProfileGeneric, req.Theme)
		if err != nil {
			s.fail(w, http.StatusInternalServerError, "render post", err)
			return
		}
		job.HTML, left = embedLocalImagesIn(rendered.HTML, postDir, rootDir)
	}

	if _, err := s.history.Snapshot(postID, entry.Post.Body, store.KindPrePublish); err != nil {
		s.log.Warn("pre-publish snapshot failed", "post", postID, "err", err)
	}

	// Opening a tab and waiting for an editor to mount is slow, so this
	// allows more time than an API call would, and more again for uploads.
	limit := 2 * time.Minute
	if len(job.Images) > 0 {
		limit = 4 * time.Minute
	}
	ctx, cancel := context.WithTimeout(r.Context(), limit)
	defer cancel()

	res, err := s.bridge.Publish(ctx, job)

	rec := &store.PublishRecord{
		PostID: postID, Platform: req.Platform,
		ContentHash: entry.Hash, CreatedAt: time.Now().Unix(),
	}
	if err != nil {
		rec.Status, rec.Error = "failed", err.Error()
		_ = s.db.AddPublishRecord(rec)
		s.fail(w, http.StatusBadGateway, err.Error(), err)
		return
	}
	if !res.OK {
		rec.Status, rec.Error = "failed", res.Error
		_ = s.db.AddPublishRecord(rec)
		s.fail(w, http.StatusBadGateway, res.Error, nil)
		return
	}

	// The article is filled into the editor, not posted: the user reviews
	// and publishes it themselves on the platform.
	rec.Status, rec.RemoteURL = "filled", res.URL
	if err := s.db.AddPublishRecord(rec); err != nil {
		s.log.Warn("record publish failed", "err", err)
	}
	outdated := len(job.Images) > 0 && res.Failed == nil
	if outdated {
		for _, image := range job.Images {
			left = append(left, image.Name)
		}
	}
	left = append(left, res.Failed...)
	slices.Sort(left)
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "filled", "url": res.URL,
		// Images to be added by hand, and whether a newer extension would
		// have uploaded them.
		"missing": slices.Compact(left), "outdated": outdated,
	})
}
