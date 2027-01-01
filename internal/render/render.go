// Package render turns markdown into HTML for a given target.
//
// Rendering happens here rather than in the browser so that what the user
// previews is exactly what gets published: one pipeline, one result.
package render

import (
	"bytes"
	"fmt"
	"sync"

	chromahtml "github.com/alecthomas/chroma/v2/formatters/html"
	"github.com/yuin/goldmark"
	highlighting "github.com/yuin/goldmark-highlighting/v2"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/util"
	"go.abhg.dev/goldmark/frontmatter"
)

// Profile selects what the output is for. The same markdown renders
// differently depending on where it is going.
type Profile string

const (
	// ProfilePreview targets the in-app preview: a stylesheet is kept as a
	// <style> block, which is smaller and faster than inlining.
	ProfilePreview Profile = "preview"
	// ProfileWeChat targets the WeChat editor, which strips <style>, so
	// every rule has to be inlined onto the elements themselves.
	ProfileWeChat Profile = "wechat"
	// ProfileGeneric targets editors that accept ordinary semantic HTML.
	ProfileGeneric Profile = "generic"
	// ProfileRich targets cowrite's own rich-text editor, whose content is
	// converted back with ToMarkdown: whatever markdown cannot be read off
	// the HTML again is recorded in it.
	ProfileRich Profile = "rich"
	// ProfileSource also records the source of formulas and diagrams, for
	// formats that cannot hold the drawings.
	ProfileSource Profile = "source"
)

// Result is rendered output plus what the caller needs to present it.
type Result struct {
	HTML  string `json:"html"`
	CSS   string `json:"css"`
	Theme string `json:"theme"`
}

// Renderer holds the configured goldmark pipelines.
//
// Building a goldmark instance is expensive relative to rendering, so they
// are built once and reused; goldmark is safe for concurrent use.
type Renderer struct {
	once     sync.Once
	markdown goldmark.Markdown
	// preview is markdown plus source-line tags for scroll sync.
	preview goldmark.Markdown
	// rich records sources and leaves code unhighlighted, since the
	// highlighter's output does not say which language it was.
	rich goldmark.Markdown
	// source is rich without what only an editor needs.
	source goldmark.Markdown
	cache  *svgCache
	math   *mathRenderer
}

func New() *Renderer {
	return &Renderer{cache: newSVGCache(), math: &mathRenderer{}}
}

func (r *Renderer) init() {
	r.once.Do(func() {
		r.markdown = newMarkdown(mathExt{r: r}, highlighter(), imageExt{captions: true})
		r.preview = newMarkdown(mathExt{r: r}, highlighter(), imageExt{captions: true})
		r.preview.Parser().AddOptions(parser.WithASTTransformers(
			util.Prioritized(sourceLines{}, 1000),
		))
		r.rich = newMarkdown(mathExt{r: r, keep: true}, imageExt{}, rawHTMLExt{})
		r.source = newMarkdown(mathExt{r: r, keep: true}, imageExt{})
	})
}

func highlighter() goldmark.Extender {
	return highlighting.NewHighlighting(
		highlighting.WithStyle("github"),
		// Emit inline styles rather than CSS classes: WeChat drops
		// <style>, and chroma inlines more accurately than a generic CSS
		// inliner can.
		highlighting.WithFormatOptions(chromahtml.WithClasses(false)),
	)
}

func newMarkdown(extra ...goldmark.Extender) goldmark.Markdown {
	return goldmark.New(
		goldmark.WithExtensions(append([]goldmark.Extender{
			extension.GFM,
			extension.Footnote,
			extension.DefinitionList,
			&frontmatter.Extender{},
		}, extra...)...),
		goldmark.WithParserOptions(parser.WithAutoHeadingID()),
		goldmark.WithRendererOptions(
			// Raw HTML in a post is the author's own, and the output is
			// sanitized per target before it leaves the app.
			html.WithUnsafe(),
		),
	)
}

// Render converts markdown to HTML for the given profile and theme.
func (r *Renderer) Render(md string, profile Profile, themeID string) (*Result, error) {
	r.init()

	theme, ok := FindTheme(themeID)
	if !ok {
		theme = DefaultTheme()
	}

	gm := r.markdown
	switch profile {
	case ProfilePreview:
		gm = r.preview
	case ProfileRich:
		gm = r.rich
	case ProfileSource:
		gm = r.source
	}
	var buf bytes.Buffer
	if err := gm.Convert([]byte(md), &buf); err != nil {
		return nil, fmt.Errorf("render markdown: %w", err)
	}
	body := r.applyMermaid(buf.String(), profile == ProfileRich || profile == ProfileSource)

	switch profile {
	case ProfileWeChat:
		out, err := ToWeChat(body, theme)
		if err != nil {
			return nil, err
		}
		return &Result{HTML: out, Theme: theme.ID}, nil

	case ProfileGeneric, ProfileRich, ProfileSource:
		return &Result{HTML: body, Theme: theme.ID}, nil

	default: // ProfilePreview
		return &Result{
			HTML:  `<div class="cw-root">` + body + `</div>`,
			CSS:   theme.CSS,
			Theme: theme.ID,
		}, nil
	}
}
