package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/corollad/cowrite/internal/publish/browser"
	"github.com/corollad/cowrite/internal/store"
	"github.com/go-chi/chi/v5"
)

// filler is the browser that articles are filled in with.
type filler interface {
	Fill(ctx context.Context, job browser.Job) (*browser.Result, error)
}

type browserPublishRequest struct {
	Platform string       `json:"platform"`
	Form     browser.Form `json:"form"`
	// Title overrides the post's title for platforms with tighter limits.
	Title string `json:"title,omitempty"`
}

// handleBrowserStatus reports the local browser cowrite can drive and the
// platforms published through it.
func (s *Server) handleBrowserStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"browser":          browser.Name(),
		"browserPlatforms": browser.Platforms,
	})
}

// handlePublishBrowser fills a post into the platform's own editor, in a
// browser that cowrite runs.
func (s *Server) handlePublishBrowser(w http.ResponseWriter, r *http.Request) {
	postID := chi.URLParam(r, "id")
	p, err := s.db.GetPost(postID)
	if err != nil {
		s.failPostLookup(w, err)
		return
	}
	var req browserPublishRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.fail(w, http.StatusBadRequest, "invalid request body", err)
		return
	}
	platform, ok := browser.Find(req.Platform)
	limits, known := platform.Forms[req.Form]
	if !ok || !known {
		s.fail(w, http.StatusBadRequest, "不支持的平台", nil)
		return
	}
	entry, err := s.ws.Load(s.ws.Abs(p.Path))
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "read post file", err)
		return
	}
	meta, err := s.metaOf(p, entry.Post)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "read article properties", err)
		return
	}
	postDir := filepath.Dir(s.ws.Abs(p.Path))
	rootDir := s.imageRoot(p)
	c, err := s.composeIn(entry.Post.Body, entry.Post.Meta.Title, postDir, rootDir, platform.Plain(req.Form))
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "render post", err)
		return
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = entry.Post.Meta.Title
	}
	job := browser.Job{
		Platform: platform, Form: req.Form,
		Title: title, Summary: meta.Summary,
		HTML: c.HTML, Text: c.Text, Images: c.Images,
	}
	data, ct, hasCover := s.readCoverIn(meta.Cover, postDir, rootDir)
	if !hasCover && meta.Cover != "" {
		s.fail(w, http.StatusBadRequest, errCoverUnreadable.Error(), nil)
		return
	}
	cover := browser.Image{Name: meta.Cover, Type: ct, Data: data}
	if req.Form == browser.Note {
		job.HTML, job.Text = "", c.caption()
		if job.Images = noteImages(c, cover); len(job.Images) == 0 {
			s.fail(w, http.StatusBadRequest, "图文至少要有一张图片：在正文里插入，或添加封面", nil)
			return
		}
	} else if hasCover {
		job.Cover = &cover
	} else if limits.Cover {
		s.fail(w, http.StatusBadRequest, "这个平台的文章必须有封面，请先添加", nil)
		return
	}

	if _, err := s.history.Snapshot(postID, entry.Post.Body, store.KindPrePublish); err != nil {
		s.log.Warn("pre-publish snapshot failed", "post", postID, "err", err)
	}

	// Pictures are uploaded one after the other, on whatever connection
	// there is.
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute+time.Duration(len(job.Images))*20*time.Second)
	defer cancel()
	res, err := s.browser.Fill(ctx, job)

	rec := &store.PublishRecord{
		PostID: postID, Platform: platform.ID,
		ContentHash: entry.Hash, CreatedAt: time.Now().Unix(),
	}
	if err != nil {
		// Having to sign in first is not a failed try.
		var attention *browser.Attention
		if errors.As(err, &attention) {
			s.fail(w, http.StatusConflict, err.Error(), err)
			return
		}
		if errors.Is(err, context.DeadlineExceeded) {
			err = errors.New("用时太久，已停止。请看看浏览器窗口里填到了哪一步")
		}
		if r.Context().Err() == nil {
			rec.Status, rec.Error = "failed", err.Error()
			_ = s.db.AddPublishRecord(rec)
		}
		s.fail(w, http.StatusBadGateway, err.Error(), err)
		return
	}
	// No address: the editor's shows nothing of this in another browser.
	rec.Status = "filled"
	if err := s.db.AddPublishRecord(rec); err != nil {
		s.log.Warn("record publish failed", "err", err)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "filled",
		"missing": append(append([]string{}, c.Missing...), res.Missing...),
		"notes":   append([]string{}, res.Notes...),
	})
}

// noteImages are the pictures of an article as a post of pictures: the cover
// first, which may be one of them.
func noteImages(c *composed, cover browser.Image) []browser.Image {
	if len(cover.Data) == 0 {
		return c.Images
	}
	out := []browser.Image{cover}
	for _, i := range c.Images {
		if string(i.Data) != string(cover.Data) {
			out = append(out, i)
		}
	}
	return out
}
