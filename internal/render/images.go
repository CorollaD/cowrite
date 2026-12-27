package render

import (
	"html"
	"regexp"
	"strings"

	"github.com/JohannesKaufmann/dom"
	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
	xhtml "golang.org/x/net/html"
)

// Markdown can give an image a title but no size. The title is shown as a
// caption under an image that has a paragraph to itself; an image with a
// size is written as an <img> tag, which markdown passes through.

type imageExt struct{ captions bool }

func (e imageExt) Extend(m goldmark.Markdown) {
	// Before source lines are noted, which want the final blocks.
	m.Parser().AddOptions(parser.WithASTTransformers(util.Prioritized(e, 900)))
}

var (
	loneImgRe  = regexp.MustCompile(`(?i)^<img\b[^<>]*>$`)
	imgTitleRe = regexp.MustCompile(`(?i)\stitle="([^"]*)"`)
	percentRe  = regexp.MustCompile(`^[1-9]\d?%$|^100%$`)
)

func (e imageExt) Transform(doc *ast.Document, reader text.Reader, _ parser.Context) {
	src := reader.Source()
	var tags []*ast.HTMLBlock
	var paras []*ast.Paragraph
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			switch n := n.(type) {
			case *ast.HTMLBlock:
				tags = append(tags, n)
			case *ast.Paragraph:
				paras = append(paras, n)
			}
		}
		return ast.WalkContinue, nil
	})

	// A tag alone on its line is a block of raw HTML, so it would sit outside
	// any paragraph, unlike the same image without a size.
	for _, b := range tags {
		tag := strings.TrimSpace(string(b.Lines().Value(src)))
		if !loneImgRe.MatchString(tag) {
			continue
		}
		p := ast.NewParagraph()
		p.SetLines(b.Lines())
		p.SetBlankPreviousLines(b.HasBlankPreviousLines())
		img := ast.NewString([]byte(tag))
		img.SetCode(true) // written as it is
		p.AppendChild(p, img)
		b.Parent().ReplaceChild(b.Parent(), b, p)
		paras = append(paras, p)
	}

	if !e.captions {
		return
	}
	for _, p := range paras {
		title := loneImageTitle(p, src)
		if title == "" {
			continue
		}
		// The two are centred together: the image may be narrower than the text.
		p.SetAttributeString("class", []byte("cw-figure"))
		caption := ast.NewParagraph()
		caption.SetAttributeString("class", []byte("cw-caption"))
		caption.AppendChild(caption, ast.NewString([]byte(html.EscapeString(title))))
		caption.FirstChild().(*ast.String).SetCode(true)
		p.Parent().InsertAfter(p.Parent(), p, caption)
	}
}

// loneImageTitle is the title of the image that is all a paragraph holds.
func loneImageTitle(p *ast.Paragraph, src []byte) string {
	if p.ChildCount() != 1 {
		return ""
	}
	tag := ""
	switch n := p.FirstChild().(type) {
	case *ast.Image:
		return strings.TrimSpace(html.UnescapeString(string(n.Title)))
	case *ast.String:
		tag = string(n.Value)
	case *ast.RawHTML:
		tag = string(n.Segments.Value(src))
	}
	if !loneImgRe.MatchString(tag) {
		return ""
	}
	if m := imgTitleRe.FindStringSubmatch(tag); m != nil {
		return strings.TrimSpace(html.UnescapeString(m[1]))
	}
	return ""
}

// renderSizedImage writes an image that was given a width as HTML.
func renderSizedImage(_ converter.Context, w converter.Writer, n *xhtml.Node) converter.RenderStatus {
	width, src := dom.GetAttributeOr(n, "width", ""), dom.GetAttributeOr(n, "src", "")
	// Pictures from web pages come with pixel sizes nobody chose here.
	if !percentRe.MatchString(width) || src == "" {
		return converter.RenderTryNext
	}
	out := `<img src="` + html.EscapeString(src) + `" alt="` + html.EscapeString(dom.GetAttributeOr(n, "alt", "")) + `"`
	if title := dom.GetAttributeOr(n, "title", ""); title != "" {
		out += ` title="` + html.EscapeString(title) + `"`
	}
	out = strings.ReplaceAll(out, "\n", " ")
	w.WriteString(out + ` width="` + width + `">`)
	return converter.RenderSuccess
}

// widthToStyle repeats an image's width as a style, the form WeChat keeps.
func widthToStyle(img *xhtml.Node) {
	width := dom.GetAttributeOr(img, "width", "")
	if !percentRe.MatchString(width) {
		return
	}
	for i, a := range img.Attr {
		if a.Key == "style" {
			img.Attr[i].Val = strings.TrimSuffix(strings.TrimSpace(a.Val), ";") + "; width: " + width
			return
		}
	}
	img.Attr = append(img.Attr, xhtml.Attribute{Key: "style", Val: "width: " + width})
}
