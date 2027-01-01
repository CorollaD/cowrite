package render

import (
	"html"
	"regexp"
	"slices"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
	xhtml "golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// A post may hold HTML that markdown has no form for: a comment, a video, a
// <details>. The rich-text editor is saved by converting what it shows back
// to markdown, which would drop them, so they are shown as blocks that
// cannot be edited and that carry their source, as formulas do.

type rawHTMLExt struct{}

func (e rawHTMLExt) Extend(m goldmark.Markdown) {
	// After imageExt, which makes paragraphs of images with a size.
	m.Parser().AddOptions(parser.WithASTTransformers(util.Prioritized(e, 950)))
}

// Tags that ToMarkdown finds a form for. The others keep their source.
var (
	keptInline = []string{"a", "b", "br", "code", "del", "em", "font", "i", "img", "kbd",
		"mark", "s", "span", "strike", "strong", "sub", "sup", "u"}
	keptBlock = []string{"blockquote", "h1", "h2", "h3", "h4", "h5", "h6", "hr", "li",
		"ol", "p", "div", "pre", "table", "tbody", "td", "th", "thead", "tr", "ul"}
)

var rawTagRe = regexp.MustCompile(`(?s)^<(/?)([A-Za-z][A-Za-z0-9-]*)(.*?)/?>$`)

// convertible tells whether markdown, or the HTML ToMarkdown writes, can say
// all that a tag does. Attributes of a block, such as its alignment, cannot
// be said.
func convertible(t xhtml.Token) bool {
	attr := func(key string) string {
		for _, a := range t.Attr {
			if a.Key == key {
				return a.Val
			}
		}
		return ""
	}
	switch {
	case t.Data == "a":
		return attr("href") != ""
	case t.Data == "img":
		return attr("src") != ""
	case t.Data == "span":
		return len(t.Attr) == 0 || FilterStyle(attr("style")) != ""
	case slices.Contains(keptBlock, t.Data):
		return len(t.Attr) == 0
	}
	return slices.Contains(keptInline, t.Data)
}

func (rawHTMLExt) Transform(doc *ast.Document, reader text.Reader, _ parser.Context) {
	src := reader.Source()
	var blocks []*ast.HTMLBlock
	var inline []*ast.RawHTML
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			switch n := n.(type) {
			case *ast.HTMLBlock:
				blocks = append(blocks, n)
			case *ast.RawHTML:
				inline = append(inline, n)
			}
		}
		return ast.WalkContinue, nil
	})

	for _, b := range blocks {
		raw := string(b.Lines().Value(src))
		if b.HasClosure() {
			raw += string(b.ClosureLine.Value(src))
		}
		raw = strings.TrimRight(raw, "\n")
		if convertibleBlock(raw) {
			continue
		}
		// A string can only be inline, and a text block adds nothing.
		box := ast.NewTextBlock()
		box.AppendChild(box, code(`<div class="cw-html" contenteditable="false" `+
			SourceAttr+`="`+html.EscapeString(raw)+`">`+shownHTML(raw)+"</div>"))
		b.Parent().ReplaceChild(b.Parent(), b, box)
	}

	// The end tag of a pair goes the way its start tag went.
	var within ast.Node
	var open map[string][]bool
	for _, n := range inline {
		if p := blockOf(n); p != within {
			within, open = p, map[string][]bool{}
		}
		raw := string(n.Segments.Value(src))
		keep := false
		if m := rawTagRe.FindStringSubmatch(raw); m != nil {
			name := strings.ToLower(m[2])
			if stack := open[name]; m[1] != "" {
				if len(stack) > 0 {
					keep = stack[len(stack)-1]
					open[name] = stack[:len(stack)-1]
				}
			} else {
				z := xhtml.NewTokenizer(strings.NewReader(raw))
				z.Next()
				keep = convertible(z.Token())
				open[name] = append(stack, keep)
			}
		}
		if !keep {
			source := html.EscapeString(raw)
			n.Parent().ReplaceChild(n.Parent(), n, code(`<span class="cw-html" contenteditable="false" `+
				SourceAttr+`="`+source+`">`+source+"</span>"))
		}
	}
}

// code is a piece of HTML that is written as it is.
func code(s string) *ast.String {
	n := ast.NewString([]byte(s))
	n.SetCode(true)
	return n
}

func blockOf(n ast.Node) ast.Node {
	for n != nil && n.Type() == ast.TypeInline {
		n = n.Parent()
	}
	return n
}

func convertibleBlock(raw string) bool {
	z := xhtml.NewTokenizer(strings.NewReader(raw))
	for {
		switch z.Next() {
		case xhtml.ErrorToken:
			return true
		case xhtml.CommentToken, xhtml.DoctypeToken:
			return false
		case xhtml.StartTagToken, xhtml.SelfClosingTagToken:
			if !convertible(z.Token()) {
				return false
			}
		case xhtml.EndTagToken:
			if t := z.Token(); !slices.Contains(keptInline, t.Data) && !slices.Contains(keptBlock, t.Data) {
				return false
			}
		}
	}
}

// shownHTML is what the editor shows for a block of HTML: the block itself,
// with every tag closed so that it cannot reach past its box, or the source
// of one in which there is nothing to see.
func shownHTML(raw string) string {
	source := "<pre>" + html.EscapeString(raw) + "</pre>"
	nodes, err := xhtml.ParseFragment(strings.NewReader(raw),
		&xhtml.Node{Type: xhtml.ElementNode, Data: "div", DataAtom: atom.Div})
	if err != nil {
		return source
	}
	visible := false
	var look func(n *xhtml.Node)
	look = func(n *xhtml.Node) {
		switch n.Type {
		case xhtml.TextNode:
			visible = visible || strings.TrimSpace(n.Data) != ""
		case xhtml.ElementNode:
			switch n.DataAtom {
			case atom.Script, atom.Style, atom.Template, atom.Noscript, atom.Iframe, atom.Object:
				return
			case atom.Img, atom.Video, atom.Audio, atom.Svg, atom.Hr:
				visible = true
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				look(c)
			}
		}
	}
	var out strings.Builder
	for _, n := range nodes {
		if n.Type == xhtml.ElementNode && (n.DataAtom == atom.Style || n.DataAtom == atom.Script) {
			continue // would reach the whole page
		}
		look(n)
		if err := xhtml.Render(&out, n); err != nil {
			return source
		}
	}
	if !visible {
		return source
	}
	return out.String()
}
