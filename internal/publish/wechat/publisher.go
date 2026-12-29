package wechat

import (
	"context"
	"fmt"
	"strings"

	"github.com/corollad/cowrite/internal/publish"
	"golang.org/x/net/html"
)

// Publisher submits articles to the WeChat draft box.
//
// It stops at the draft rather than broadcasting: sending to subscribers
// is irreversible, so the last step stays a human click in WeChat's own
// console.
type Publisher struct {
	client *Client
	author string
}

func NewPublisher(c *Client, author string) *Publisher {
	return &Publisher{client: c, author: author}
}

func (p *Publisher) Platform() string { return "wechat" }

func (p *Publisher) Caps() publish.Caps {
	return publish.Caps{
		Channel:       publish.ChannelAPI,
		DraftOnly:     true,
		RequiresCover: true,
		LinksAllowed:  false, // stripped for unverified accounts
		TitleLimit:    TitleLimit,
		DigestLimit:   DigestLimit,
	}
}

func (p *Publisher) Validate(ctx context.Context) error {
	return p.client.Validate(ctx)
}

// Publish uploads the images, rewrites the body to point at them, and
// creates the draft.
func (p *Publisher) Publish(ctx context.Context, a publish.Article) (*publish.Result, error) {
	title := TrimTitle(a.Title)
	if title == "" {
		return nil, fmt.Errorf("标题不能为空")
	}
	// WeChat rejects a draft with no cover, but only after the body images
	// have been uploaded. Failing here keeps the error understandable and
	// avoids spending the material quota on a submission that cannot land.
	if len(a.Cover) == 0 {
		return nil, fmt.Errorf("公众号草稿必须有封面图：在发布窗口里添加，或在文章开头写一行 cover: 图片文件名")
	}

	cover, coverCT, err := fitImage(a.Cover, maxCoverImage)
	if err != nil {
		return nil, fmt.Errorf("封面: %w", err)
	}

	body := a.HTML
	// Body images must live on mmbiz.qpic.cn; anything else is stripped by
	// the editor, leaving the article with broken images.
	for i, img := range a.Images {
		if len(img.Data) == 0 {
			continue
		}
		data, ct, err := fitImage(img.Data, maxBodyImage)
		if err != nil {
			return nil, fmt.Errorf("正文图片 %s: %w", img.SrcURL, err)
		}
		url, err := p.client.UploadImage(ctx, data, fmt.Sprintf("image-%d%s", i, extFor(ct)), ct)
		if err != nil {
			return nil, fmt.Errorf("上传正文图片 %s 失败: %w", img.SrcURL, err)
		}
		// The whole attribute is matched: a bare filename may also occur in
		// the text, or as the tail of another image's name.
		body = strings.ReplaceAll(body,
			`src="`+html.EscapeString(img.SrcURL)+`"`, `src="`+html.EscapeString(url)+`"`)
	}

	thumbID, err := p.client.UploadThumb(ctx, cover, "cover"+extFor(coverCT), coverCT)
	if err != nil {
		return nil, fmt.Errorf("上传封面失败: %w", err)
	}

	author := a.Author
	if author == "" {
		author = p.author
	}

	mediaID, err := p.client.AddDraft(ctx, []DraftArticle{{
		ArticleType:  "news",
		Title:        title,
		Author:       author,
		Digest:       TrimDigest(a.Digest),
		Content:      body,
		ThumbMediaID: thumbID,
	}})
	if err != nil {
		return nil, err
	}

	return &publish.Result{
		RemoteID: mediaID,
		// Drafts have no URL of their own, and the console's inner pages need
		// a session token, so this is its front page.
		RemoteURL: "https://mp.weixin.qq.com/",
		Status:    "draft",
	}, nil
}

func extFor(contentType string) string {
	switch {
	case strings.Contains(contentType, "png"):
		return ".png"
	case strings.Contains(contentType, "gif"):
		return ".gif"
	default:
		return ".jpg"
	}
}
