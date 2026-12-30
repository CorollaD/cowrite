package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/corollad/cowrite/internal/publish"
	"github.com/corollad/cowrite/internal/publish/wechat"
	"github.com/corollad/cowrite/internal/render"
	"github.com/corollad/cowrite/internal/store"
	"github.com/go-chi/chi/v5"
	"golang.org/x/net/html"
)

const (
	settingWeChatAppID  = "wechat.appid"
	settingWeChatAuthor = "wechat.author"
	secretWeChatSecret  = "wechat"
)

type wechatConfig struct {
	AppID     string `json:"appId"`
	Author    string `json:"author"`
	HasSecret bool   `json:"hasSecret"`
}

func (s *Server) wechatSettings() (wechatConfig, error) {
	var c wechatConfig
	var err error
	if c.AppID, err = s.db.GetSetting(settingWeChatAppID); err != nil {
		return c, err
	}
	if c.Author, err = s.db.GetSetting(settingWeChatAuthor); err != nil {
		return c, err
	}
	secret, err := s.secrets.Get(secretWeChatSecret)
	if err != nil {
		return c, err
	}
	c.HasSecret = secret != ""
	return c, nil
}

func (s *Server) handleGetPublishConfig(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.wechatSettings()
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "read publish config", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"wechat": cfg})
}

type savePublishConfigRequest struct {
	AppID     string `json:"appId"`
	Author    string `json:"author"`
	AppSecret string `json:"appSecret"`
}

func (s *Server) handleSavePublishConfig(w http.ResponseWriter, r *http.Request) {
	var req savePublishConfigRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.fail(w, http.StatusBadRequest, "invalid request body", err)
		return
	}
	for k, v := range map[string]string{
		settingWeChatAppID:  req.AppID,
		settingWeChatAuthor: req.Author,
	} {
		if err := s.db.SetSetting(k, v); err != nil {
			s.fail(w, http.StatusInternalServerError, "save publish config", err)
			return
		}
	}
	if req.AppSecret != "" {
		if err := s.secrets.Set(secretWeChatSecret, req.AppSecret); err != nil {
			s.fail(w, http.StatusInternalServerError, "save app secret", err)
			return
		}
	}
	cfg, err := s.wechatSettings()
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "read publish config", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"wechat": cfg})
}

// wechatPublisher builds a publisher from stored settings.
func (s *Server) wechatPublisher() (*wechat.Publisher, error) {
	cfg, err := s.wechatSettings()
	if err != nil {
		return nil, err
	}
	secret, err := s.secrets.Get(secretWeChatSecret)
	if err != nil {
		return nil, err
	}
	if cfg.AppID == "" || secret == "" {
		return nil, errNotConfigured
	}
	// The token is shared through settings so it survives restarts and is
	// not re-minted per process, which would invalidate the live one.
	client := wechat.New(cfg.AppID, secret, settingTokenStore{s.db})
	// Lets the API be pointed at a local stand-in for end-to-end testing
	// without real credentials; unset in normal use.
	if base := os.Getenv("COWRITE_WECHAT_API"); base != "" {
		client.BaseURL = base
	}
	return wechat.NewPublisher(client, cfg.Author), nil
}

type settingTokenStore struct{ db *store.DB }

func (t settingTokenStore) Get(k string) (string, error) { return t.db.GetSetting(k) }
func (t settingTokenStore) Set(k, v string) error        { return t.db.SetSetting(k, v) }

var errNotConfigured = &configError{"公众号尚未配置，请先填写 AppID 和 AppSecret"}

type configError struct{ msg string }

func (e *configError) Error() string { return e.msg }

func (s *Server) handleValidateWeChat(w http.ResponseWriter, r *http.Request) {
	p, err := s.wechatPublisher()
	if err != nil {
		s.fail(w, http.StatusBadRequest, err.Error(), err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := p.Validate(ctx); err != nil {
		s.fail(w, http.StatusBadGateway, err.Error(), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

type publishRequest struct {
	Title  string `json:"title"`
	Digest string `json:"digest"`
	Theme  string `json:"theme"`
}

// handlePublishWeChat submits the post as a WeChat draft.
func (s *Server) handlePublishWeChat(w http.ResponseWriter, r *http.Request) {
	// An empty body is fine (digest and theme are optional); a malformed
	// one is a client bug and must not publish with silent defaults.
	var req publishRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err != io.EOF {
		s.fail(w, http.StatusBadRequest, "invalid request body", err)
		return
	}
	res, code, err := s.publishWeChat(r.Context(), chi.URLParam(r, "id"), req)
	if err != nil {
		s.fail(w, code, err.Error(), err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// publishWeChat renders the post for WeChat and submits it as a draft. On
// failure it also returns the HTTP status that describes it.
func (s *Server) publishWeChat(ctx context.Context, postID string, req publishRequest) (*publish.Result, int, error) {
	p, err := s.db.GetPost(postID)
	if err != nil {
		return nil, http.StatusNotFound, fmt.Errorf("post not found")
	}
	pub, err := s.wechatPublisher()
	if err != nil {
		return nil, http.StatusBadRequest, err
	}

	postDir := filepath.Dir(s.ws.Abs(p.Path))
	rootDir := s.imageRoot(p)
	entry, err := s.ws.Load(s.ws.Abs(p.Path))
	if err != nil {
		return nil, http.StatusInternalServerError, fmt.Errorf("read post file: %w", err)
	}

	rendered, err := s.renderer.Render(entry.Post.Body, render.ProfileWeChat, req.Theme)
	if err != nil {
		return nil, http.StatusInternalServerError, fmt.Errorf("render for wechat: %w", err)
	}

	meta, err := s.metaOf(p, entry.Post)
	if err != nil {
		return nil, http.StatusInternalServerError, fmt.Errorf("read article properties: %w", err)
	}
	if req.Digest == "" {
		req.Digest = meta.Summary
	}
	images := collectLocalImagesIn(rendered.HTML, postDir, rootDir)
	cover, coverCT, ok := s.readCoverIn(meta.Cover, postDir, rootDir)
	if !ok && meta.Cover != "" {
		return nil, http.StatusBadRequest, errCoverUnreadable
	}

	// Snapshot before publishing so there is a record of exactly what went out.
	if _, err := s.history.Snapshot(postID, entry.Post.Body, store.KindPrePublish); err != nil {
		s.log.Warn("pre-publish snapshot failed", "post", postID, "err", err)
	}

	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()

	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = entry.Post.Meta.Title
	}
	res, err := pub.Publish(ctx, publish.Article{
		Title:   title,
		Digest:  req.Digest,
		HTML:    rendered.HTML,
		Cover:   cover,
		CoverCT: coverCT,
		Images:  images,
	})

	rec := &store.PublishRecord{
		PostID: postID, Platform: "wechat",
		ContentHash: entry.Hash, CreatedAt: time.Now().Unix(),
	}
	if err != nil {
		rec.Status, rec.Error = "failed", err.Error()
		_ = s.db.AddPublishRecord(rec)
		return nil, http.StatusBadGateway, err
	}
	rec.Status, rec.RemoteID, rec.RemoteURL = res.Status, res.RemoteID, res.RemoteURL
	if err := s.db.AddPublishRecord(rec); err != nil {
		s.log.Warn("record publish failed", "err", err)
	}
	return res, http.StatusOK, nil
}

func (s *Server) handleListPublishRecords(w http.ResponseWriter, r *http.Request) {
	records, err := s.db.ListPublishRecords(chi.URLParam(r, "id"))
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "list publish records", err)
		return
	}
	if records == nil {
		records = []store.PublishRecord{}
	}
	writeJSON(w, http.StatusOK, records)
}

// collectLocalImages finds <img> tags pointing at files in the post's own
// directory and loads them so they can be re-hosted.
func collectLocalImages(htmlStr, postDir string) []publish.Image {
	return collectLocalImagesIn(htmlStr, postDir, postDir)
}

func collectLocalImagesIn(htmlStr, postDir, rootDir string) []publish.Image {
	doc, err := html.Parse(strings.NewReader(htmlStr))
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []publish.Image

	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "img" {
			for _, a := range n.Attr {
				if a.Key != "src" || seen[a.Val] {
					continue
				}
				seen[a.Val] = true
				if data, ct, ok := readLocalImageIn(a.Val, postDir, rootDir); ok {
					out = append(out, publish.Image{SrcURL: a.Val, Data: data, CT: ct})
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return out
}

// isRemoteImage reports whether an image needs no file from this machine.
func isRemoteImage(src string) bool {
	for _, p := range []string{"http://", "https://", "//", "data:"} {
		if strings.HasPrefix(src, p) {
			return true
		}
	}
	return false
}

// readLocalImage loads an image referenced relative to the post, refusing
// to escape the post's directory.
func readLocalImage(src, postDir string) ([]byte, string, bool) {
	return readLocalImageIn(src, postDir, postDir)
}

// readLocalImageIn loads an image referenced relative to postDir while
// refusing to escape rootDir.
func readLocalImageIn(src, postDir, rootDir string) ([]byte, string, bool) {
	if isRemoteImage(src) {
		return nil, "", false
	}
	if rootDir == "" {
		rootDir = postDir
	}
	root := filepath.Clean(rootDir)
	// Rendering percent-encodes the path, so 配图.png arrives as
	// %E9%85%8D%E5%9B%BE.png. The literal name is tried first, since a cover
	// is written unencoded and a filename may contain a percent sign.
	names := []string{src}
	if dec, err := url.PathUnescape(src); err == nil && dec != src {
		names = append(names, dec)
	}
	var clean string
	var data []byte
	err := os.ErrNotExist
	for _, name := range names {
		if filepath.IsAbs(name) {
			continue
		}
		clean = filepath.Clean(filepath.Join(postDir, name))
		if !strings.HasPrefix(clean, root+string(os.PathSeparator)) {
			continue
		}
		if data, err = os.ReadFile(clean); err == nil {
			break
		}
	}
	if err != nil {
		return nil, "", false
	}
	ct := mime.TypeByExtension(filepath.Ext(clean))
	if ct == "" {
		ct = "image/jpeg"
	}
	return data, ct, true
}
