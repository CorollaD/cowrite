package render

import (
	"encoding/base64"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/vanng822/go-premailer/premailer"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// wechatCSSAllowlist is the set of CSS properties WeChat's editor keeps.
// Layout properties (position, float, flex, grid) are dropped rather than
// shipped broken, since WeChat handles them inconsistently at best.
var wechatCSSAllowlist = map[string]bool{
	"color": true, "background": true, "background-color": true,
	"font-size": true, "font-weight": true, "font-style": true,
	"font-family": true, "line-height": true, "letter-spacing": true,
	"text-align": true, "text-decoration": true, "text-indent": true,
	"margin": true, "margin-top": true, "margin-right": true,
	"margin-bottom": true, "margin-left": true,
	"padding": true, "padding-top": true, "padding-right": true,
	"padding-bottom": true, "padding-left": true,
	"border": true, "border-top": true, "border-right": true,
	"border-bottom": true, "border-left": true, "border-radius": true,
	"border-collapse": true, "border-color": true, "border-width": true,
	"border-style": true,
	"max-width":    true, "min-width": true, "width": true,
	"max-height": true, "min-height": true, "height": true,
	"overflow-x": true, "word-break": true, "word-wrap": true,
	"overflow-wrap": true, "white-space": true,
	"vertical-align": true, "display": true,
	"box-sizing": true, "list-style-type": true,
}

// droppedTags are removed entirely, contents and all.
var droppedTags = map[atom.Atom]bool{
	atom.Script: true, atom.Style: true, atom.Link: true,
	atom.Meta: true, atom.Iframe: true, atom.Object: true,
}

// chromaPreRe matches the inline style chroma emits on <pre>. Stripping it
// before inlining lets the active theme's own code background apply cleanly
// without a duplicate background / background-color conflict.
var chromaPreRe = regexp.MustCompile(`<pre\s+style="[^"]*-webkit-text-size-adjust:\s*none;?[^"]*">`)

// ToWeChat produces HTML for the WeChat article editor and draft API.
//
// WeChat strips <style> blocks and aggressively overrides inherited or
// relative styles, so the theme is inlined onto each element first, then
// normalized to concrete px values, explicit typography, and compact markup
// without inter-tag newlines that the draft API turns into blank lines.
func ToWeChat(body string, theme Theme) (string, error) {
	body = chromaPreRe.ReplaceAllString(body, "<pre>")
	doc := fmt.Sprintf("<html><head><style>%s</style></head><body><div class=\"cw-root\">%s</div></body></html>",
		theme.CSS, body)

	p, err := premailer.NewPremailerFromString(doc, &premailer.Options{
		RemoveClasses:     false, // handled below, after inlining
		CssToAttributes:   false,
		KeepBangImportant: false,
	})
	if err != nil {
		return "", fmt.Errorf("inline css: %w", err)
	}
	inlined, err := p.Transform()
	if err != nil {
		return "", fmt.Errorf("inline css: %w", err)
	}

	cleaned, err := sanitizeWeChat(inlined)
	if err != nil {
		return "", err
	}
	// WeChat's editor drops inline <svg>, so formulas and diagrams have to
	// travel as images. A data URI keeps them self-contained; the editor
	// re-hosts them on its own CDN when the draft is saved.
	return svgToImage(cleaned), nil
}

// sanitizeWeChat rewrites the inlined document into WeChat-safe markup.
func sanitizeWeChat(doc string) (string, error) {
	node, err := html.Parse(strings.NewReader(doc))
	if err != nil {
		return "", fmt.Errorf("parse html: %w", err)
	}

	body := findBody(node)
	if body == nil {
		return "", fmt.Errorf("rendered document has no body")
	}
	cleanNode(body, wechatCtx{fontSize: 16})

	var sb strings.Builder
	for c := body.FirstChild; c != nil; c = c.NextSibling {
		if err := html.Render(&sb, c); err != nil {
			return "", fmt.Errorf("render html: %w", err)
		}
	}
	return sb.String(), nil
}

var (
	svgRe = regexp.MustCompile(`(?s)<svg\b.*?</svg>`)
	// svgAlignRe finds what lines an inline formula up with its text.
	svgAlignRe = regexp.MustCompile(`^<svg\b[^>]*style="[^"]*(vertical-align: [^;"]+)`)
)

// svgToImage rewrites each inline SVG as an <img> with a data URI.
func svgToImage(in string) string {
	return svgRe.ReplaceAllStringFunc(in, func(svg string) string {
		encoded := base64.StdEncoding.EncodeToString([]byte(svg))
		// Oversized data URIs are worse than a missing image; leave very
		// large diagrams as-is so the failure is visible rather than a
		// silently broken article.
		if len(encoded) > 1<<20 {
			return svg
		}
		style := "max-width: 100%"
		if m := svgAlignRe.FindStringSubmatch(svg); m != nil {
			style += "; " + m[1]
		}
		return fmt.Sprintf(
			`<img src="data:image/svg+xml;base64,%s" style="%s"/>`,
			encoded, style)
	})
}

func findBody(n *html.Node) *html.Node {
	if n.Type == html.ElementNode && n.DataAtom == atom.Body {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if found := findBody(c); found != nil {
			return found
		}
	}
	return nil
}

// wechatCtx carries inherited typography down the tree so em units can be
// resolved to px and block elements can state their own styles explicitly.
type wechatCtx struct {
	fontSize   float64
	lineHeight string
	color      string
	fontStyle  string
	inPre      bool
	inList     bool
	ulDepth    int
}

// structuralParents are containers whose whitespace-only text children
// containing newlines are stripped so WeChat's draft API does not turn
// formatting newlines between tags into extra blank lines or list items.
var structuralParents = map[atom.Atom]bool{
	atom.Body: true, atom.Section: true, atom.Div: true,
	atom.Ul: true, atom.Ol: true, atom.Blockquote: true,
	atom.Table: true, atom.Thead: true, atom.Tbody: true, atom.Tfoot: true,
	atom.Tr: true, atom.Dl: true,
}

var (
	blockTags = map[atom.Atom]bool{
		atom.P: true, atom.Div: true, atom.Section: true, atom.Ul: true, atom.Ol: true,
		atom.Li: true, atom.Blockquote: true, atom.Pre: true, atom.Table: true,
		atom.Hr: true, atom.H1: true, atom.H2: true, atom.H3: true, atom.H4: true,
		atom.H5: true, atom.H6: true, atom.Dl: true, atom.Dt: true, atom.Dd: true,
	}
)

func isCJK(r rune) bool {
	return r >= 0x2e80 && r <= 0xffff
}

// collapseSoftBreaks removes raw newlines inside inline text nodes so WeChat's
// draft API cannot convert them into stray line breaks. Adjacent CJK runes
// join directly without inserting a space; Latin words join with a single space.
func collapseSoftBreaks(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	runes := []rune(s)
	var b strings.Builder
	b.Grow(len(s))
	for i, r := range runes {
		if r != '\n' {
			b.WriteRune(r)
			continue
		}
		var prev, next rune
		if i > 0 {
			prev = runes[i-1]
		}
		if i+1 < len(runes) {
			next = runes[i+1]
		}
		if isCJK(prev) || isCJK(next) {
			continue
		}
		b.WriteByte(' ')
	}
	return b.String()
}

// cleanNode walks the tree applying the WeChat rules in place.
func cleanNode(n *html.Node, ctx wechatCtx) {
	var next *html.Node
	for c := n.FirstChild; c != nil; c = next {
		next = c.NextSibling // captured now: c may be removed or wrapped below

		if c.Type == html.CommentNode {
			n.RemoveChild(c)
			continue
		}
		if c.Type == html.TextNode {
			if ctx.inPre {
				continue
			}
			if structuralParents[n.DataAtom] && strings.TrimSpace(c.Data) == "" && strings.Contains(c.Data, "\n") {
				n.RemoveChild(c)
				continue
			}
			if strings.Contains(c.Data, "\n") {
				s := c.Data
				if c.PrevSibling == nil || isBlockElement(c.PrevSibling) {
					s = strings.TrimLeft(s, "\r\n")
				}
				if c.NextSibling == nil || isBlockElement(c.NextSibling) {
					s = strings.TrimRight(s, "\r\n")
				}
				s = collapseSoftBreaks(s)
				if s == "" {
					n.RemoveChild(c)
					continue
				}
				c.Data = s
			}
			continue
		}
		if c.Type != html.ElementNode {
			continue
		}
		if droppedTags[c.DataAtom] {
			n.RemoveChild(c)
			continue
		}
		// Internal anchor links back to footnote refs do not work in WeChat.
		if c.DataAtom == atom.A && hasClass(c, "footnote-backref") {
			n.RemoveChild(c)
			continue
		}

		// WeChat's editor mangles <div>; <section> is what every WeChat
		// typesetting tool emits instead.
		if c.DataAtom == atom.Div {
			c.Data = "section"
			c.DataAtom = atom.Section
		}

		// Form controls are stripped, and with them whether a task is done.
		if c.DataAtom == atom.Input {
			box := "☐"
			for _, a := range c.Attr {
				if a.Key == "checked" {
					box = "☑"
				}
			}
			n.InsertBefore(&html.Node{Type: html.TextNode, Data: box}, c)
			n.RemoveChild(c)
			continue
		}
		if c.DataAtom == atom.Svg {
			cleanSVG(c)
			continue
		}

		isFigure := hasClass(c, "cw-figure")
		isTaskList := c.DataAtom == atom.Ul && hasTaskItems(c)

		if c.DataAtom == atom.Pre {
			hardenCode(c)
		}
		if c.DataAtom == atom.Img {
			widthToStyle(c)
		}

		decls := parseDecls(getAttr(c, "style"))
		childCtx := resolveStyles(&decls, ctx)

		var tableWrapMargin string
		switch c.DataAtom {
		case atom.Section:
			if len(decls) > 0 {
				decls.setDefault("box-sizing", "border-box")
			}
		case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
			decls.setDefault("font-size", fmtPx(childCtx.fontSize))
			decls.setDefault("line-height", childCtx.lineHeight)
			decls.setDefault("color", childCtx.color)
			decls.setDefault("box-sizing", "border-box")
		case atom.P:
			if isFigure && nextElementHasClass(c, "cw-caption") {
				decls.set("margin", "18px 0 6px")
			} else if ctx.inList {
				decls.set("margin", "4px 0")
			}
			decls.setDefault("font-size", fmtPx(childCtx.fontSize))
			decls.setDefault("line-height", childCtx.lineHeight)
			decls.setDefault("color", childCtx.color)
			if childCtx.fontStyle != "" {
				decls.setDefault("font-style", childCtx.fontStyle)
			}
		case atom.Blockquote:
			decls.setDefault("display", "block")
			decls.setDefault("box-sizing", "border-box")
			decls.setDefault("font-size", fmtPx(childCtx.fontSize))
			decls.setDefault("line-height", childCtx.lineHeight)
			decls.setDefault("color", childCtx.color)
		case atom.Ul, atom.Ol:
			if isTaskList {
				decls.set("list-style-type", "none")
				decls.set("padding-left", "4px")
			} else if c.DataAtom == atom.Ul {
				marker := "disc"
				if ctx.ulDepth == 1 {
					marker = "circle"
				} else if ctx.ulDepth >= 2 {
					marker = "square"
				}
				decls.setDefault("list-style-type", marker)
			} else {
				decls.setDefault("list-style-type", "decimal")
			}
			if ctx.inList {
				decls.set("margin", "6px 0")
			}
			decls.setDefault("box-sizing", "border-box")
			childCtx.inList = true
			if c.DataAtom == atom.Ul {
				childCtx.ulDepth++
			}
		case atom.Li:
			decls.setDefault("font-size", fmtPx(childCtx.fontSize))
			decls.setDefault("line-height", childCtx.lineHeight)
			decls.setDefault("color", childCtx.color)
		case atom.Pre:
			// WeChat's draft editor overrides or strips styles on <pre>; a
			// styled <section> holding a block <code> keeps background, padding,
			// border-radius, and horizontal scroll intact.
			c.Data = "section"
			c.DataAtom = atom.Section
			decls.setDefault("font-size", fmtPx(childCtx.fontSize))
			decls.setDefault("line-height", childCtx.lineHeight)
			decls.setDefault("color", childCtx.color)
			decls.setDefault("white-space", "pre")
			decls.setDefault("overflow-x", "auto")
			decls.setDefault("text-align", "left")
			decls.setDefault("box-sizing", "border-box")
			childCtx.inPre = true
		case atom.Code:
			if ctx.inPre {
				decls.delete("border-radius")
				decls.set("background-color", "transparent")
				decls.set("padding", "0")
				decls.setDefault("font-size", fmtPx(childCtx.fontSize))
				decls.setDefault("line-height", childCtx.lineHeight)
				decls.setDefault("color", childCtx.color)
				decls.set("display", "block")
				decls.set("white-space", "pre")
				decls.set("overflow-x", "auto")
				decls.set("word-break", "normal")
			}
		case atom.Table:
			if m, ok := decls.get("margin"); ok {
				tableWrapMargin = m
			} else {
				tableWrapMargin = "18px 0"
			}
			decls.set("margin", "0")
			decls.setDefault("width", "100%")
			decls.setDefault("border-collapse", "collapse")
			decls.setDefault("box-sizing", "border-box")
		case atom.Th, atom.Td:
			decls.setDefault("font-size", fmtPx(childCtx.fontSize))
			decls.setDefault("line-height", childCtx.lineHeight)
			decls.setDefault("color", childCtx.color)
			decls.setDefault("word-break", "break-word")
			decls.setDefault("box-sizing", "border-box")
		case atom.Hr:
			decls.set("border", "none")
			decls.setDefault("height", "0")
		case atom.Img:
			decls.setDefault("max-width", "100%")
			decls.setDefault("height", "auto")
			if isSoleChildOfParagraph(c) {
				decls.setDefault("display", "block")
				decls.setDefault("margin", "0 auto")
			}
		}

		c.Attr = filterAttrsWithStyle(c.Attr, decls.String())
		cleanNode(c, childCtx)

		if c.DataAtom == atom.Li {
			wrapListItemInline(c, childCtx)
		}
		if c.DataAtom == atom.Table {
			wrapTable(n, c, tableWrapMargin)
		}
	}
}

func isBlockElement(n *html.Node) bool {
	return n != nil && n.Type == html.ElementNode && blockTags[n.DataAtom]
}

func getAttr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

func hasClass(n *html.Node, class string) bool {
	for _, f := range strings.Fields(getAttr(n, "class")) {
		if f == class {
			return true
		}
	}
	return false
}

func nextElementHasClass(n *html.Node, class string) bool {
	for s := n.NextSibling; s != nil; s = s.NextSibling {
		if s.Type == html.TextNode && strings.TrimSpace(s.Data) == "" {
			continue
		}
		return s.Type == html.ElementNode && hasClass(s, class)
	}
	return false
}

// hasTaskItems reports whether a <ul> contains GFM task-list checkboxes.
func hasTaskItems(ul *html.Node) bool {
	for li := ul.FirstChild; li != nil; li = li.NextSibling {
		if li.Type != html.ElementNode || li.DataAtom != atom.Li {
			continue
		}
		for c := li.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.ElementNode && c.DataAtom == atom.Input {
				return true
			}
			if c.Type == html.ElementNode && c.DataAtom == atom.P {
				for gc := c.FirstChild; gc != nil; gc = gc.NextSibling {
					if gc.Type == html.ElementNode && gc.DataAtom == atom.Input {
						return true
					}
				}
			}
		}
	}
	return false
}

func isSoleChildOfParagraph(img *html.Node) bool {
	p := img.Parent
	if p == nil || p.DataAtom != atom.P {
		return false
	}
	for c := p.FirstChild; c != nil; c = c.NextSibling {
		if c == img {
			continue
		}
		if c.Type == html.TextNode && strings.TrimSpace(c.Data) == "" {
			continue
		}
		return false
	}
	return true
}

// wrapListItemInline wraps direct inline runs inside <li> in a styled <section>
// so WeChat's editor does not wrap bare list text in unstyled <p> elements.
func wrapListItemInline(li *html.Node, ctx wechatCtx) {
	var secStyle cssDecls
	secStyle.set("margin", "0")
	secStyle.setDefault("font-size", fmtPx(ctx.fontSize))
	secStyle.setDefault("line-height", ctx.lineHeight)
	secStyle.setDefault("color", ctx.color)
	styleStr := secStyle.String()

	var run []*html.Node
	flush := func(before *html.Node) {
		if len(run) == 0 {
			return
		}
		allBlank := true
		for _, node := range run {
			if node.Type != html.TextNode || strings.TrimSpace(node.Data) != "" {
				allBlank = false
				break
			}
		}
		if allBlank {
			for _, node := range run {
				li.RemoveChild(node)
			}
			run = nil
			return
		}
		sec := &html.Node{
			Type:     html.ElementNode,
			Data:     "section",
			DataAtom: atom.Section,
			Attr:     []html.Attribute{{Key: "style", Val: styleStr}},
		}
		li.InsertBefore(sec, before)
		for _, node := range run {
			li.RemoveChild(node)
			sec.AppendChild(node)
		}
		run = nil
	}

	var next *html.Node
	for c := li.FirstChild; c != nil; c = next {
		next = c.NextSibling
		if isBlockElement(c) {
			flush(c)
			continue
		}
		run = append(run, c)
	}
	flush(nil)
}

// wrapTable wraps <table> in a scrollable <section> so wide tables do not
// overflow mobile screens in WeChat.
func wrapTable(parent, table *html.Node, margin string) {
	var style cssDecls
	style.set("overflow-x", "auto")
	style.set("margin", margin)
	style.set("max-width", "100%")
	style.set("box-sizing", "border-box")
	sec := &html.Node{
		Type:     html.ElementNode,
		Data:     "section",
		DataAtom: atom.Section,
		Attr:     []html.Attribute{{Key: "style", Val: style.String()}},
	}
	parent.InsertBefore(sec, table)
	parent.RemoveChild(table)
	sec.AppendChild(table)
}

// cleanSVG removes scripting from a drawing and nothing else. It becomes a
// self-contained image, so the rules for page markup do not apply, and its
// parts refer to each other by id: an arrowhead is a marker used by name.
func cleanSVG(n *html.Node) {
	n.Attr = slices.DeleteFunc(n.Attr, func(a html.Attribute) bool {
		return strings.HasPrefix(strings.ToLower(a.Key), "on")
	})
	var next *html.Node
	for c := n.FirstChild; c != nil; c = next {
		next = c.NextSibling
		if c.Type == html.ElementNode && strings.EqualFold(c.Data, "script") {
			n.RemoveChild(c)
			continue
		}
		cleanSVG(c)
	}
}

// hardenCode spells out the line breaks and indentation of a code block.
// WeChat's editor collapses whitespace even inside <pre>, which would run
// the code together on one line.
func hardenCode(pre *html.Node) {
	var texts []*html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.TextNode {
				texts = append(texts, c)
				continue
			}
			// The highlighter lays lines out as flex rows; with explicit
			// breaks that would space every line twice.
			for i, a := range c.Attr {
				if a.Key == "style" {
					c.Attr[i].Val = flexRe.ReplaceAllString(a.Val, "")
				}
			}
			walk(c)
		}
	}
	walk(pre)

	// The newline ending the last line would show as an empty one.
	if len(texts) > 0 {
		last := texts[len(texts)-1]
		last.Data = strings.TrimSuffix(last.Data, "\n")
	}
	spaces := strings.NewReplacer(" ", "\u00a0", "\t", "\u00a0\u00a0\u00a0\u00a0")
	for _, t := range texts {
		for i, line := range strings.Split(t.Data, "\n") {
			if i > 0 {
				t.Parent.InsertBefore(&html.Node{
					Type: html.ElementNode, Data: "br", DataAtom: atom.Br}, t)
			}
			if line != "" {
				t.Parent.InsertBefore(&html.Node{
					Type: html.TextNode, Data: spaces.Replace(line)}, t)
			}
		}
		t.Parent.RemoveChild(t)
	}

	simplifyCodeSpans(pre)
}

// simplifyCodeSpans removes empty <span> nodes and unwraps redundant chroma
// line wrappers or color-only spans around pure whitespace/line breaks.
func simplifyCodeSpans(n *html.Node) {
	var next *html.Node
	for c := n.FirstChild; c != nil; c = next {
		next = c.NextSibling
		if c.Type != html.ElementNode {
			continue
		}
		simplifyCodeSpans(c)
		if c.DataAtom != atom.Span {
			continue
		}
		if c.FirstChild == nil {
			n.RemoveChild(c)
			continue
		}
		style := strings.TrimSpace(getAttr(c, "style"))
		if style == "" || isWhitespaceOrBrOnly(c) {
			for gc := c.FirstChild; gc != nil; {
				gnext := gc.NextSibling
				c.RemoveChild(gc)
				n.InsertBefore(gc, c)
				gc = gnext
			}
			n.RemoveChild(c)
		}
	}
}

func isWhitespaceOrBrOnly(n *html.Node) bool {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		switch c.Type {
		case html.TextNode:
			if strings.Trim(c.Data, " \t\r\n\u00a0") != "" {
				return false
			}
		case html.ElementNode:
			if c.DataAtom != atom.Br {
				return false
			}
		default:
			return false
		}
	}
	return true
}

var flexRe = regexp.MustCompile(`display:\s*flex;?`)

func filterAttrsWithStyle(attrs []html.Attribute, style string) []html.Attribute {
	out := attrs[:0]
	wroteStyle := false
	for _, a := range attrs {
		key := strings.ToLower(a.Key)
		switch {
		case key == "class" || key == "id":
			// Dead weight once styles are inlined, and WeChat may filter on them.
			continue
		case strings.HasPrefix(key, "on"):
			continue // event handlers
		case key == "style":
			if style != "" && !wroteStyle {
				out = append(out, html.Attribute{Key: "style", Val: style})
				wroteStyle = true
			}
			continue
		case key == "href" || key == "src":
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(a.Val)), "javascript:") {
				continue
			}
		}
		out = append(out, a)
	}
	if style != "" && !wroteStyle {
		out = append(out, html.Attribute{Key: "style", Val: style})
	}
	return out
}

// ---- CSS declaration parsing and normalization ----------------------------

type cssDecl struct {
	name  string
	value string
}

type cssDecls []cssDecl

func (d cssDecls) index(name string) int {
	for i := range d {
		if d[i].name == name {
			return i
		}
	}
	return -1
}

func (d cssDecls) get(name string) (string, bool) {
	if i := d.index(name); i >= 0 {
		return d[i].value, true
	}
	return "", false
}

func (d *cssDecls) set(name, value string) {
	if value == "" {
		return
	}
	if i := d.index(name); i >= 0 {
		(*d)[i].value = value
		return
	}
	*d = append(*d, cssDecl{name: name, value: value})
}

func (d *cssDecls) setDefault(name, value string) {
	if value == "" || d.index(name) >= 0 {
		return
	}
	*d = append(*d, cssDecl{name: name, value: value})
}

func (d *cssDecls) delete(name string) {
	if i := d.index(name); i >= 0 {
		*d = append((*d)[:i], (*d)[i+1:]...)
	}
}

func (d cssDecls) String() string {
	if len(d) == 0 {
		return ""
	}
	parts := make([]string, len(d))
	for i, decl := range d {
		parts[i] = decl.name + ": " + decl.value
	}
	return strings.Join(parts, "; ")
}

// filterStyle keeps only the declarations WeChat honors, normalized so quotes
// and shorthand quirks cannot break WeChat's draft API sanitizer.
func filterStyle(style string) string {
	return parseDecls(style).String()
}

func parseDecls(style string) cssDecls {
	var out cssDecls
	for _, decl := range strings.Split(style, ";") {
		decl = strings.TrimSpace(decl)
		if decl == "" {
			continue
		}
		name, value, ok := strings.Cut(decl, ":")
		if !ok {
			continue
		}
		name = strings.ToLower(strings.TrimSpace(name))
		value = strings.TrimSpace(value)
		if value == "" || !wechatCSSAllowlist[name] {
			continue
		}
		if strings.Contains(strings.ToLower(value), "url(") {
			continue
		}
		switch name {
		case "font-family":
			// Quotes become &#34;/&#39; in HTML attributes, which WeChat's
			// draft API sanitizer chokes on, truncating the style attribute.
			value = strings.NewReplacer(`"`, "", `'`, "").Replace(value)
		case "background":
			if isSimpleColorValue(value) {
				name = "background-color"
				if strings.EqualFold(value, "none") {
					value = "transparent"
				}
			}
		case "background-color":
			if strings.EqualFold(value, "none") {
				value = "transparent"
			}
		case "border":
			if value == "0" {
				value = "none"
			}
		}
		out.set(name, value)
	}
	return out
}

func isSimpleColorValue(v string) bool {
	low := strings.ToLower(strings.TrimSpace(v))
	if low == "none" || low == "transparent" {
		return true
	}
	if strings.HasPrefix(low, "#") || strings.HasPrefix(low, "rgb(") ||
		strings.HasPrefix(low, "rgba(") || strings.HasPrefix(low, "hsl(") ||
		strings.HasPrefix(low, "hsla(") {
		return !strings.ContainsAny(low, " \t") || strings.HasSuffix(low, ")")
	}
	return !strings.ContainsAny(low, " \t/")
}

// resolveStyles converts relative em units to concrete px values and computes
// the inherited typography context for descendants.
func resolveStyles(decls *cssDecls, parent wechatCtx) wechatCtx {
	ctx := parent
	if ctx.fontSize <= 0 {
		ctx.fontSize = 16
	}

	// 1. Resolve font-size first against parent.fontSize.
	if fs, ok := decls.get("font-size"); ok {
		if px, ok := parsePx(fs); ok && px > 0 {
			ctx.fontSize = px
		} else if em, ok := parseEm(fs); ok && em > 0 {
			ctx.fontSize = parent.fontSize * em
			decls.set("font-size", fmtPx(ctx.fontSize))
		}
	}

	// 2. Resolve em units in spacing/sizing properties against this element's fontSize.
	for i := range *decls {
		name := (*decls)[i].name
		val := (*decls)[i].value
		switch name {
		case "margin", "margin-top", "margin-right", "margin-bottom", "margin-left":
			(*decls)[i].value = resolveEmTokens(val, ctx.fontSize, true)
		case "padding", "padding-top", "padding-right", "padding-bottom", "padding-left",
			"border-radius", "text-indent":
			(*decls)[i].value = resolveEmTokens(val, ctx.fontSize, false)
		case "color":
			if strings.EqualFold(val, "inherit") && parent.color != "" {
				(*decls)[i].value = parent.color
			}
		}
	}

	// 3. Record updated inherited typography for descendants.
	if lh, ok := decls.get("line-height"); ok && !strings.EqualFold(lh, "inherit") {
		ctx.lineHeight = lh
	}
	if col, ok := decls.get("color"); ok && !strings.EqualFold(col, "inherit") {
		ctx.color = col
	}
	if fst, ok := decls.get("font-style"); ok && !strings.EqualFold(fst, "inherit") {
		ctx.fontStyle = fst
	}
	return ctx
}

func parsePx(v string) (float64, bool) {
	s, ok := strings.CutSuffix(strings.ToLower(strings.TrimSpace(v)), "px")
	if !ok {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	return f, err == nil
}

func parseEm(v string) (float64, bool) {
	low := strings.ToLower(strings.TrimSpace(v))
	if strings.HasSuffix(low, "rem") {
		return 0, false
	}
	s, ok := strings.CutSuffix(low, "em")
	if !ok {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	return f, err == nil
}

func fmtPx(px float64) string {
	if math.Abs(px) < 0.5 {
		return "0"
	}
	return strconv.Itoa(int(math.Round(px))) + "px"
}

func resolveEmTokens(val string, basePx float64, clampNeg bool) string {
	fields := strings.Fields(val)
	if len(fields) == 0 {
		return val
	}
	changed := false
	for i, f := range fields {
		if em, ok := parseEm(f); ok {
			px := em * basePx
			if clampNeg && px < 0 {
				fields[i] = "0"
			} else {
				fields[i] = fmtPx(px)
			}
			changed = true
		} else if clampNeg {
			if px, ok := parsePx(f); ok && px < 0 {
				fields[i] = "0"
				changed = true
			}
		}
	}
	if !changed {
		return val
	}
	return strings.Join(fields, " ")
}
