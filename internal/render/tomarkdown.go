package render

import (
	"bytes"
	"fmt"
	"strings"
	"sync"

	"github.com/JohannesKaufmann/dom"
	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/base"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/commonmark"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/strikethrough"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/table"
	"golang.org/x/net/html"
)

// keptStyles are the inline styles that survive the trip back to markdown.
//
// Markdown has no syntax for colour or type size, so text formatted in the
// rich-text editor keeps them as an inline <span style>. Only properties
// the publishing pipeline also honours are kept: anything else would be
// stripped on the way to WeChat anyway, and text pasted from a web page
// arrives wrapped in spans carrying dozens of declarations that would
// otherwise litter the file.
var keptStyles = map[string]bool{
	"color":            true,
	"background-color": true,
	"font-size":        true,
	"font-family":      true,
}

var (
	convOnce sync.Once
	conv     *converter.Converter
)

func markdownConverter() *converter.Converter {
	convOnce.Do(func() {
		conv = converter.NewConverter(converter.WithPlugins(
			base.NewBasePlugin(),
			commonmark.NewCommonmarkPlugin(),
			// Without these, tables and strikethrough written in rich
			// text were flattened to plain text on save.
			strikethrough.NewStrikethroughPlugin(),
			table.NewTablePlugin(
				// The default gives up on the whole table, leaving its
				// text run together, as soon as one cell has a line break.
				table.WithNewlineBehavior(table.NewlineBehaviorPreserve),
			),
		))
		conv.Register.RendererFor("br", converter.TagTypeInline, renderCellBreak, converter.PriorityEarly)
		conv.Register.RendererFor("span", converter.TagTypeInline, renderStyledSpan, converter.PriorityEarly)
		conv.Register.RendererFor("font", converter.TagTypeInline, renderFontTag, converter.PriorityEarly)
		conv.Register.RendererFor("span", converter.TagTypeInline, renderSource, converter.PriorityEarly-1)
		conv.Register.RendererFor("div", converter.TagTypeBlock, renderSource, converter.PriorityEarly-1)
		conv.Register.RendererFor("div", converter.TagTypeBlock, renderFootnotes, converter.PriorityEarly)
		conv.Register.RendererFor("sup", converter.TagTypeInline, renderFootnoteRef, converter.PriorityEarly)
		conv.Register.RendererFor("a", converter.TagTypeInline, renderFootnoteBackref, converter.PriorityEarly)
		conv.Register.RendererFor("input", converter.TagTypeInline, renderCheckbox, converter.PriorityEarly)
		conv.Register.RendererFor("li", converter.TagTypeBlock, renderTightItem, converter.PriorityEarly)
		conv.Register.RendererFor("img", converter.TagTypeInline, renderSizedImage, converter.PriorityEarly)
		for _, tag := range []string{"u", "sub", "sup", "kbd", "mark"} {
			conv.Register.RendererFor(tag, converter.TagTypeInline, renderKeptTag, converter.PriorityEarly+1)
		}
		conv.Register.RendererFor("dl", converter.TagTypeBlock, renderDefinitions, converter.PriorityEarly)
	})
	return conv
}

// ToMarkdown converts edited rich text back into markdown source.
//
// The file on disk stays markdown regardless of which mode was used to
// write it, so switching modes never changes what is stored.
func ToMarkdown(htmlStr string) (string, error) {
	doc, err := html.Parse(strings.NewReader(htmlStr))
	if err != nil {
		return "", fmt.Errorf("parse html: %w", err)
	}
	// Whitespace is collapsed by looking at the text around it, and a drawing
	// has none, so the space after a formula would vanish. The drawing is not
	// needed: renderSource writes the recorded source.
	for _, n := range dom.FindAllNodes(doc, func(c *html.Node) bool {
		_, ok := dom.GetAttribute(c, SourceAttr)
		return ok
	}) {
		for n.FirstChild != nil {
			n.RemoveChild(n.FirstChild)
		}
		n.AppendChild(&html.Node{Type: html.TextNode, Data: "x"})
	}
	joinLines(doc)
	prepareTables(doc)
	out, err := markdownConverter().ConvertNode(doc)
	if err != nil {
		return "", fmt.Errorf("convert html to markdown: %w", err)
	}
	md := string(out)
	// contenteditable leaves trailing blank lines as people edit.
	return strings.TrimRight(md, " \n\t") + "\n", nil
}

// joinLines takes out the line breaks beside Chinese text, which would
// become spaces that nobody typed.
func joinLines(n *html.Node) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		switch {
		case c.Type == html.TextNode && strings.TrimSpace(c.Data) != "":
			c.Data = collapseSoftBreaks(c.Data)
		case c.Type == html.ElementNode && c.Data != "pre" && c.Data != "code":
			joinLines(c)
		}
	}
}

// FilterStyle keeps only the declarations in keptStyles, normalised.
func FilterStyle(style string) string {
	var kept []string
	for _, decl := range strings.Split(style, ";") {
		name, value, ok := strings.Cut(decl, ":")
		if !ok {
			continue
		}
		name = strings.ToLower(strings.TrimSpace(name))
		// Browsers quote font names with double quotes, which would end the
		// style attribute this is written into; single quotes mean the same.
		value = strings.ReplaceAll(strings.TrimSpace(value), `"`, "'")
		// An angle bracket has no business in any kept property and would
		// break out of the attribute.
		if !keptStyles[name] || value == "" || strings.ContainsAny(value, "<>") {
			continue
		}
		kept = append(kept, name+": "+value)
	}
	return strings.Join(kept, "; ")
}

func renderStyledSpan(ctx converter.Context, w converter.Writer, n *html.Node) converter.RenderStatus {
	style := FilterStyle(dom.GetAttributeOr(n, "style", ""))
	if style == "" {
		// Nothing worth keeping: fall through and write the text alone.
		return converter.RenderTryNext
	}
	return wrapInline(ctx, w, n, `<span style="`+style+`">`, "</span>")
}

// renderFontTag maps the legacy <font> that some browsers emit for colour
// and face onto the same span form.
func renderFontTag(ctx converter.Context, w converter.Writer, n *html.Node) converter.RenderStatus {
	var decls []string
	if c := dom.GetAttributeOr(n, "color", ""); c != "" {
		decls = append(decls, "color: "+c)
	}
	if f := dom.GetAttributeOr(n, "face", ""); f != "" {
		decls = append(decls, "font-family: "+f)
	}
	style := FilterStyle(strings.Join(decls, "; "))
	if style == "" {
		return converter.RenderTryNext
	}
	return wrapInline(ctx, w, n, `<span style="`+style+`">`, "</span>")
}

// renderKeptTag keeps what markdown has no form for, such as underlined
// text, as HTML.
func renderKeptTag(ctx converter.Context, w converter.Writer, n *html.Node) converter.RenderStatus {
	return wrapInline(ctx, w, n, "<"+n.Data+">", "</"+n.Data+">")
}

// renderDefinitions writes a list of terms, each followed by ": " and what
// it means.
func renderDefinitions(ctx converter.Context, w converter.Writer, n *html.Node) converter.RenderStatus {
	var out strings.Builder
	last := ""
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Data != "dt" && c.Data != "dd" {
			continue
		}
		var part bytes.Buffer
		ctx.RenderChildNodes(ctx, &part, c)
		text := strings.Trim(part.String(), " \n")
		switch {
		case c.Data == "dt" && last == "dd":
			out.WriteString("\n\n" + text)
		case c.Data == "dt":
			out.WriteString("\n" + text)
		case last == "":
			return converter.RenderTryNext // nothing that it explains
		default:
			sep := "\n"
			if dom.FindFirstNode(c, func(n *html.Node) bool { return n.Data == "p" }) != nil {
				sep = "\n\n" // one with paragraphs has a line between
			}
			// Indented, the lines that follow stay part of it.
			out.WriteString(sep + ": " + strings.ReplaceAll(text, "\n", "\n  "))
		}
		last = c.Data
	}
	w.WriteString("\n\n" + strings.Trim(out.String(), "\n") + "\n\n")
	return converter.RenderSuccess
}

func wrapInline(ctx converter.Context, w converter.Writer, n *html.Node, open, closeTag string) converter.RenderStatus {
	w.WriteString(open)
	// Children are still converted, so bold inside a coloured span stays
	// markdown bold rather than becoming more HTML.
	ctx.RenderChildNodes(ctx, w, n)
	w.WriteString(closeTag)
	return converter.RenderSuccess
}

// renderSource puts back the markdown a formula or diagram was drawn from.
func renderSource(_ converter.Context, w converter.Writer, n *html.Node) converter.RenderStatus {
	md, ok := dom.GetAttribute(n, SourceAttr)
	if !ok {
		return converter.RenderTryNext
	}
	if n.Data == "div" {
		md = "\n\n" + md + "\n\n"
	}
	w.WriteString(md)
	return converter.RenderSuccess
}

// renderTightItem keeps a nested list right under its item. The converter
// puts an empty line between, which makes the whole list a loose one, with
// a paragraph's space around every item.
func renderTightItem(ctx converter.Context, w converter.Writer, n *html.Node) converter.RenderStatus {
	nested := false
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		switch c.Data {
		case "ul":
			nested = true
		case "ol":
			// A list can only follow text directly if it starts at 1.
			if dom.GetAttributeOr(c, "start", "1") != "1" {
				return converter.RenderTryNext
			}
			nested = true
		default:
			if c.Type == html.ElementNode && (nested || cellBlocks[c.DataAtom] || c.Data == "table") {
				return converter.RenderTryNext
			}
		}
	}
	if !nested {
		return converter.RenderTryNext
	}
	var out bytes.Buffer
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		var part bytes.Buffer
		ctx.RenderNodes(ctx, &part, c)
		if c.Data != "ul" && c.Data != "ol" {
			out.Write(part.Bytes())
			continue
		}
		text := bytes.TrimSpace(out.Bytes())
		out.Reset()
		out.Write(append(bytes.Clone(text), '\n'))
		out.Write(bytes.TrimSpace(part.Bytes()))
	}
	w.WriteString("\n\n" + out.String() + "\n\n")
	return converter.RenderSuccess
}

// renderCheckbox keeps task lists: the box is the only trace of [ ] in HTML.
func renderCheckbox(_ converter.Context, w converter.Writer, n *html.Node) converter.RenderStatus {
	if dom.GetAttributeOr(n, "type", "") != "checkbox" {
		return converter.RenderTryNext
	}
	box := "[ ]"
	if _, checked := dom.GetAttribute(n, "checked"); checked {
		box = "[x]"
	}
	if next := n.NextSibling; next == nil || !strings.HasPrefix(next.Data, " ") {
		box += " "
	}
	w.WriteString(box)
	return converter.RenderSuccess
}

// footnoteID extracts the number from goldmark's "#fn:1" and "fn:1".
func footnoteID(s string) (string, bool) {
	return strings.CutPrefix(strings.TrimPrefix(s, "#"), "fn:")
}

func renderFootnoteRef(_ converter.Context, w converter.Writer, n *html.Node) converter.RenderStatus {
	a := n.FirstChild
	if a == nil || !dom.HasClass(a, "footnote-ref") {
		return converter.RenderTryNext
	}
	id, ok := footnoteID(dom.GetAttributeOr(a, "href", ""))
	if !ok {
		return converter.RenderTryNext
	}
	w.WriteString("[^" + id + "]")
	return converter.RenderSuccess
}

// renderFootnoteBackref drops the arrow leading back to the text, which
// rendering adds again.
func renderFootnoteBackref(_ converter.Context, _ converter.Writer, n *html.Node) converter.RenderStatus {
	if !dom.HasClass(n, "footnote-backref") {
		return converter.RenderTryNext
	}
	return converter.RenderSuccess
}

// renderFootnotes turns the list at the end of the article back into
// [^1]: definitions.
func renderFootnotes(ctx converter.Context, w converter.Writer, n *html.Node) converter.RenderStatus {
	if !dom.HasClass(n, "footnotes") {
		return converter.RenderTryNext
	}
	for _, li := range dom.FindAllNodes(n, func(c *html.Node) bool { return c.Data == "li" }) {
		id, ok := footnoteID(dom.GetAttributeOr(li, "id", ""))
		if !ok {
			continue
		}
		var body bytes.Buffer
		ctx.RenderChildNodes(ctx, &body, li)
		// Continuation lines are indented to stay part of the footnote.
		text := strings.Trim(body.String(), " \n\u00a0")
		text = strings.ReplaceAll(text, "\n", "\n    ")
		w.WriteString("\n\n[^" + id + "]: " + text)
	}
	w.WriteString("\n\n")
	return converter.RenderSuccess
}
