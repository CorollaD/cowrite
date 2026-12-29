// Package wechat talks to the WeChat Official Account API.
//
// Neither silenceper/wechat nor PowerWeChat implements the draft box, so
// the handful of endpoints cowrite needs are written here directly.
package wechat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"
	"sync"
	"time"
)

const apiBase = "https://api.weixin.qq.com"

// TokenStore persists the access token between restarts.
//
// The token is global per AppID and refreshing it invalidates any other
// copy, so it must be shared rather than fetched per process.
type TokenStore interface {
	Get(key string) (string, error)
	Set(key, value string) error
}

type Client struct {
	AppID     string
	AppSecret string
	Store     TokenStore
	HTTP      *http.Client
	BaseURL   string // overridden in tests

	// mu makes token refresh single-flight: concurrent refreshes would
	// each mint a token and invalidate the others.
	mu      sync.Mutex
	token   string
	expires time.Time
}

func New(appID, appSecret string, store TokenStore) *Client {
	return &Client{
		AppID: appID, AppSecret: appSecret, Store: store,
		HTTP: &http.Client{Timeout: 60 * time.Second},
	}
}

func (c *Client) base() string {
	if c.BaseURL != "" {
		return c.BaseURL
	}
	return apiBase
}

// apiError is WeChat's error envelope, returned on both success and
// failure responses.
type apiError struct {
	ErrCode int    `json:"errcode"`
	ErrMsg  string `json:"errmsg"`
}

func (e apiError) err() error {
	if e.ErrCode == 0 {
		return nil
	}
	return &Error{Code: e.ErrCode, Msg: e.ErrMsg}
}

// Error is a WeChat API error, with the codes worth explaining translated
// into something a user can act on.
type Error struct {
	Code int
	Msg  string
}

func (e *Error) Error() string {
	if hint := hintFor(e.Code); hint != "" {
		return fmt.Sprintf("%s（errcode %d: %s）", hint, e.Code, e.Msg)
	}
	return fmt.Sprintf("微信接口错误 errcode %d: %s", e.Code, e.Msg)
}

// tokenRefused reports whether the access token itself was the problem.
func (e *Error) tokenRefused() bool {
	return e.Code == 40001 || e.Code == 40014 || e.Code == 42001
}

// hintFor turns the codes people actually hit into instructions.
func hintFor(code int) string {
	switch code {
	case 40164:
		return "你的 IP 不在公众号后台的白名单里。家用宽带 IP 会变，需要到「设置与开发 → 基本配置 → IP 白名单」更新"
	case 40001, 40014, 42001:
		return "access_token 无效或已过期，请重试；若持续失败请确认 AppSecret 是否正确"
	case 40013:
		return "AppID 不正确"
	case 41001:
		return "缺少 access_token"
	case 45009:
		return "接口调用超过每日限额"
	case 48001:
		return "这个接口未授权：草稿箱需要已认证的订阅号或服务号"
	case 40007, 40008:
		return "素材 media_id 无效，封面图可能上传失败"
	case 40005:
		return "公众号不支持这种图片格式，请换成 JPG 或 PNG"
	case 40009, 45001:
		return "图片太大，公众号没有接受"
	case 45002:
		return "正文太长：公众号接口要求少于 2 万字符、1MB，请拆成几篇"
	case 45003:
		return "标题太长：公众号接口最多 32 个字"
	case 45004:
		return "摘要太长：公众号最多 120 个字"
	}
	return ""
}

// token returns a valid access token, refreshing it if needed.
func (c *Client) token_(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// Refresh five minutes early so a token does not expire mid-request.
	if c.token != "" && time.Now().Before(c.expires.Add(-5*time.Minute)) {
		return c.token, nil
	}
	if c.Store != nil && c.token == "" {
		if cached, err := c.Store.Get(tokenKey(c.AppID)); err == nil && cached != "" {
			var saved struct {
				Token   string    `json:"token"`
				Expires time.Time `json:"expires"`
			}
			if json.Unmarshal([]byte(cached), &saved) == nil &&
				time.Now().Before(saved.Expires.Add(-5*time.Minute)) {
				c.token, c.expires = saved.Token, saved.Expires
				return c.token, nil
			}
		}
	}

	target := fmt.Sprintf("%s/cgi-bin/token?grant_type=client_credential&appid=%s&secret=%s",
		c.base(), url.QueryEscape(c.AppID), url.QueryEscape(c.AppSecret))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return "", err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", fmt.Errorf("获取 access_token 失败: %w", withoutURL(err))
	}
	defer resp.Body.Close()

	var out struct {
		apiError
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("解析 access_token 响应失败: %w", err)
	}
	if err := out.err(); err != nil {
		return "", err
	}

	c.token = out.AccessToken
	c.expires = time.Now().Add(time.Duration(out.ExpiresIn) * time.Second)
	if c.Store != nil {
		if blob, err := json.Marshal(map[string]any{
			"token": c.token, "expires": c.expires,
		}); err == nil {
			_ = c.Store.Set(tokenKey(c.AppID), string(blob))
		}
	}
	return c.token, nil
}

func tokenKey(appID string) string { return "wechat.token." + appID }

// withoutURL drops the request URL that net/http puts in its errors. Here
// it carries the AppSecret or a live token, and these errors reach the log,
// the publish history and the browser.
func withoutURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

// dropToken forgets a token WeChat has refused, unless another call has
// already replaced it.
func (c *Client) dropToken(token string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != token {
		return
	}
	c.token = ""
	if c.Store != nil {
		_ = c.Store.Set(tokenKey(c.AppID), "")
	}
}

// post sends a body to an API endpoint and decodes the reply into out.
//
// A cached token can be refused before it expires, because refreshing it
// anywhere else invalidates this copy, so that case gets one retry with a
// new token.
func (c *Client) post(ctx context.Context, path, query, contentType string, body []byte, out any) error {
	for retried := false; ; retried = true {
		token, err := c.token_(ctx)
		if err != nil {
			return err
		}
		err = c.postOnce(ctx, path, token, query, contentType, body, out)
		var apiErr *Error
		if retried || !errors.As(err, &apiErr) || !apiErr.tokenRefused() {
			return err
		}
		c.dropToken(token)
	}
}

func (c *Client) postOnce(ctx context.Context, path, token, query, contentType string, body []byte, out any) error {
	target := c.base() + path + "?access_token=" + url.QueryEscape(token) + query
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", contentType)

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("请求 %s 失败: %w", path, withoutURL(err))
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	var e apiError
	if json.Unmarshal(data, &e) == nil {
		if err := e.err(); err != nil {
			return err
		}
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("解析 %s 响应失败: %w", path, err)
	}
	return nil
}

// postJSON calls an API endpoint with a JSON body.
func (c *Client) postJSON(ctx context.Context, path string, body, out any) error {
	// WeChat rejects escaped non-ASCII in some fields, so HTML escaping is
	// disabled rather than using json.Marshal directly.
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(body); err != nil {
		return fmt.Errorf("encode request: %w", err)
	}
	return c.post(ctx, path, "", "application/json", buf.Bytes(), out)
}

// uploadFile posts a multipart file to a media endpoint.
func (c *Client) uploadFile(ctx context.Context, path, field, filename, contentType string, data []byte, extra map[string]string, out any) error {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)

	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition",
		fmt.Sprintf(`form-data; name="%s"; filename="%s"`, field, filename))
	if contentType != "" {
		h.Set("Content-Type", contentType)
	}
	part, err := mw.CreatePart(h)
	if err != nil {
		return err
	}
	if _, err := part.Write(data); err != nil {
		return err
	}
	for k, v := range extra {
		if err := mw.WriteField(k, v); err != nil {
			return err
		}
	}
	if err := mw.Close(); err != nil {
		return err
	}

	query := ""
	if t, ok := extra["type"]; ok {
		query = "&type=" + url.QueryEscape(t)
	}
	return c.post(ctx, path, query, mw.FormDataContentType(), buf.Bytes(), out)
}

// UploadImage uploads an inline image and returns its mmbiz URL.
//
// Body images must be re-hosted: WeChat strips <img> pointing anywhere
// else. This endpoint does not consume the permanent material quota.
func (c *Client) UploadImage(ctx context.Context, data []byte, filename, contentType string) (string, error) {
	var out struct {
		URL string `json:"url"`
	}
	err := c.uploadFile(ctx, "/cgi-bin/media/uploadimg", "media",
		filename, contentType, data, nil, &out)
	if err != nil {
		return "", err
	}
	if out.URL == "" {
		return "", fmt.Errorf("图片上传未返回 URL")
	}
	return out.URL, nil
}

// UploadThumb uploads a permanent image and returns its media_id, which a
// draft requires for its cover.
func (c *Client) UploadThumb(ctx context.Context, data []byte, filename, contentType string) (string, error) {
	var out struct {
		MediaID string `json:"media_id"`
	}
	err := c.uploadFile(ctx, "/cgi-bin/material/add_material", "media",
		filename, contentType, data, map[string]string{"type": "image"}, &out)
	if err != nil {
		return "", err
	}
	if out.MediaID == "" {
		return "", fmt.Errorf("封面上传未返回 media_id")
	}
	return out.MediaID, nil
}

// DraftArticle is one article in a draft.
type DraftArticle struct {
	ArticleType      string `json:"article_type,omitempty"`
	Title            string `json:"title"`
	Author           string `json:"author,omitempty"`
	Digest           string `json:"digest,omitempty"`
	Content          string `json:"content"`
	ContentSourceURL string `json:"content_source_url,omitempty"`
	ThumbMediaID     string `json:"thumb_media_id,omitempty"`
	NeedOpenComment  int    `json:"need_open_comment,omitempty"`
}

// AddDraft creates a draft and returns its media_id.
func (c *Client) AddDraft(ctx context.Context, articles []DraftArticle) (string, error) {
	var out struct {
		MediaID string `json:"media_id"`
	}
	body := map[string]any{"articles": articles}
	if err := c.postJSON(ctx, "/cgi-bin/draft/add", body, &out); err != nil {
		return "", err
	}
	return out.MediaID, nil
}

// Validate checks that the credentials work, without publishing anything.
func (c *Client) Validate(ctx context.Context) error {
	_, err := c.token_(ctx)
	return err
}

// TitleLimit and DigestLimit are WeChat's documented field limits.
const (
	TitleLimit  = 64
	DigestLimit = 120
)

// TrimTitle and TrimDigest cut oversized fields rather than letting the
// API reject the whole submission.
func TrimTitle(s string) string  { return trimRunes(strings.TrimSpace(s), TitleLimit) }
func TrimDigest(s string) string { return trimRunes(strings.TrimSpace(s), DigestLimit) }

func trimRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
