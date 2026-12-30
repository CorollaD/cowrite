package server

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/corollad/cowrite/internal/publish/browser"
	"github.com/corollad/cowrite/internal/render"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// composed is an article made ready for platforms that are filled in by way
// of a browser, whose editors take text and pictures separately.
type composed struct {
	HTML string // with a mark in place of each picture
	Text string // likewise, with nothing but line breaks to it
	// Images are the pictures, formulas and diagrams included.
	Images  []browser.Image
	Missing []string // names of the pictures that could not be read
}

// softBreak is a line break in the source beside Chinese, which would show
// as a space.
var softBreak = regexp.MustCompile(`([\x{2e80}-\x{ffff}])\n|\n([\x{2e80}-\x{ffff}])`)

var imageMark = regexp.MustCompile(`cowrite-image-\d{4}`)

// caption is the text to go with pictures shown apart from it.
func (c *composed) caption() string {
	lines := strings.Split(imageMark.ReplaceAllString(c.Text, ""), "\n")
	var out []string
	for _, l := range lines {
		if l = strings.TrimRight(l, " "); l != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// compose renders the body of a post. With plain, tables become lines of
// text and links only their text. A leading heading that only repeats title
// is dropped, since the platform puts the title in its own field.
func (s *Server) compose(body, title, postDir string, plain bool) (*composed, error) {
	return s.composeIn(body, title, postDir, postDir, plain)
}

func (s *Server) composeIn(body, title, postDir, rootDir string, plain bool) (*composed, error) {
	// The rich profile, as it keeps the source of formulas.
	rendered, err := s.renderer.Render(body, render.ProfileRich, "")
	if err != nil {
		return nil, err
	}
	root := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
	nodes, err := html.ParseFragment(strings.NewReader(rendered.HTML), root)
	if err != nil {
		return nil, err
	}
	for _, n := range nodes {
		root.AppendChild(n)
	}
	if title = strings.TrimSpace(title); title != "" {
		for n := root.FirstChild; n != nil; n = n.NextSibling {
			if n.Type == html.TextNode && strings.TrimSpace(n.Data) == "" {
				continue
			}
			if n.Type == html.ElementNode && n.DataAtom == atom.H1 && strings.TrimSpace(rawText(n)) == title {
				root.RemoveChild(n)
			}
			break
		}
	}
	c := &composed{}
	c.prepare(root, postDir, rootDir, plain)

	var out strings.Builder
	for n := root.FirstChild; n != nil; n = n.NextSibling {
		if err := html.Render(&out, n); err != nil {
			return nil, err
		}
	}
	c.HTML = out.String()
	var text textWriter
	text.children(root)
	c.Text = strings.TrimSpace(text.String())
	return c, nil
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func textNode(s string) *html.Node { return &html.Node{Type: html.TextNode, Data: s} }

// mark returns what stands in the place of a picture.
func (c *composed) mark(name, contentType string, data []byte) *html.Node {
	i := browser.Image{Mark: fmt.Sprintf("cowrite-image-%04d", len(c.Images)+1), Name: name, Type: contentType, Data: data}
	c.Images = append(c.Images, i)
	return textNode(i.Mark)
}

// prepare changes the children of n to what the editors take.
func (c *composed) prepare(n *html.Node, postDir, rootDir string, plain bool) {
	for child := n.FirstChild; child != nil; {
		next := child.NextSibling
		if child.Type == html.TextNode {
			child.Data = softBreak.ReplaceAllString(child.Data, "$1$2")
		} else if child.Type == html.ElementNode {
			switch class := attr(child, "class"); {
			case child.DataAtom == atom.Pre:
			case class == "footnote-backref":
				n.RemoveChild(child)
			case child.DataAtom == atom.Sup && strings.HasPrefix(attr(child, "id"), "fnref"):
				n.InsertBefore(textNode("["+rawText(child)+"]"), child)
				n.RemoveChild(child)
			case child.DataAtom == atom.Input:
				box := "☐"
				if slices.ContainsFunc(child.Attr, func(a html.Attribute) bool { return a.Key == "checked" }) {
					box = "☑"
				}
				n.InsertBefore(textNode(box), child)
				n.RemoveChild(child)
			case child.DataAtom == atom.Img:
				c.image(n, child, postDir, rootDir)
			case class == "cw-math-inline":
				n.InsertBefore(textNode(strings.Trim(attr(child, render.SourceAttr), "$")), child)
				n.RemoveChild(child)
			case class == "cw-math-display", class == "cw-diagram":
				name := "公式"
				if class == "cw-diagram" {
					name = "图表"
				}
				var svg strings.Builder
				for g := child.FirstChild; g != nil; g = g.NextSibling {
					_ = html.Render(&svg, g)
				}
				m := c.mark(name, "image/svg+xml", []byte(standalone(svg.String())))
				if class == "cw-diagram" { // a block, unlike a formula
					p := &html.Node{Type: html.ElementNode, Data: "p", DataAtom: atom.P}
					p.AppendChild(m)
					m = p
				}
				n.InsertBefore(m, child)
				n.RemoveChild(child)
			case plain && child.DataAtom == atom.Table:
				c.prepare(child, postDir, rootDir, plain)
				tableToLines(n, child)
			case plain && child.DataAtom == atom.A:
				c.prepare(child, postDir, rootDir, plain)
				for g := child.FirstChild; g != nil; g = child.FirstChild {
					child.RemoveChild(g)
					n.InsertBefore(g, child)
				}
				n.RemoveChild(child)
			default:
				c.prepare(child, postDir, rootDir, plain)
			}
		}
		child = next
	}
}

func (c *composed) image(parent, img *html.Node, postDir, rootDir string) {
	src := attr(img, "src")
	name := src
	if dec, err := url.PathUnescape(src); err == nil {
		name = dec
	}
	if data, ct, ok := readLocalImageIn(src, postDir, rootDir); ok && strings.HasPrefix(ct, "image/") {
		parent.InsertBefore(c.mark(name, ct, data), img)
		// The title of an image alone in its paragraph is its caption.
		if title := attr(img, "title"); title != "" && parent.DataAtom == atom.P && parent.LastChild == img && parent.FirstChild == img.PrevSibling {
			p := &html.Node{Type: html.ElementNode, Data: "p", DataAtom: atom.P}
			p.AppendChild(textNode(title))
			parent.Parent.InsertBefore(p, parent.NextSibling)
		}
	} else {
		if r := []rune(name); len(r) > 80 {
			name = string(r[:80]) + "…"
		}
		c.Missing = append(c.Missing, name)
	}
	parent.RemoveChild(img)
}

// standalone makes a drawing from a page one that can be a file.
func standalone(svg string) string {
	if strings.Contains(svg, "xmlns=") {
		return svg
	}
	return strings.Replace(svg, "<svg", `<svg xmlns="http://www.w3.org/2000/svg"`, 1)
}

// tableToLines puts a paragraph in place of each row of a table.
func tableToLines(parent, table *html.Node) {
	for row := range table.Descendants() {
		if row.DataAtom != atom.Tr {
			continue
		}
		var cells []string
		for cell := row.FirstChild; cell != nil; cell = cell.NextSibling {
			if cell.Type == html.ElementNode {
				var w textWriter
				w.children(cell)
				cells = append(cells, strings.TrimSpace(w.String()))
			}
		}
		p := &html.Node{Type: html.ElementNode, Data: "p", DataAtom: atom.P}
		p.AppendChild(textNode(strings.Join(cells, " | ")))
		parent.InsertBefore(p, table)
	}
	parent.RemoveChild(table)
}

// textWriter turns HTML into plain text with a line to a block.
type textWriter struct {
	strings.Builder
	last  rune
	items []int // by list the text is in: the next number, or -1 for bullets
}

func (w *textWriter) write(s string) {
	if s != "" {
		w.WriteString(s)
		w.last, _ = utf8.DecodeLastRuneInString(s)
	}
}

func (w *textWriter) newline() {
	if w.last != 0 && w.last != '\n' {
		w.write("\n")
	}
}

func (w *textWriter) children(n *html.Node) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		w.node(c)
	}
}

func (w *textWriter) node(n *html.Node) {
	if n.Type == html.TextNode {
		w.write(w.flow(n.Data))
		return
	}
	if n.Type != html.ElementNode {
		return
	}
	switch n.DataAtom {
	case atom.Script, atom.Style, atom.Svg:
	case atom.Br:
		w.write("\n")
	case atom.Pre:
		w.newline()
		w.write(strings.TrimRight(rawText(n), "\n"))
		w.newline()
	case atom.Ul, atom.Ol:
		first := -1
		if n.DataAtom == atom.Ol {
			first = 1
			_, _ = fmt.Sscan(attr(n, "start"), &first)
		}
		w.newline()
		w.items = append(w.items, first)
		w.children(n)
		w.items = w.items[:len(w.items)-1]
		w.newline()
	case atom.Li:
		w.newline()
		bullet := "• "
		if i := len(w.items) - 1; i >= 0 && w.items[i] >= 0 {
			bullet = fmt.Sprintf("%d. ", w.items[i])
			w.items[i]++
		}
		w.write(bullet)
		// The first paragraph goes on the line of the bullet.
		w.last = '\n'
		w.children(n)
		w.newline()
	case atom.Td, atom.Th:
		w.children(n)
		if next := n.NextSibling; next != nil {
			w.write(" ")
		}
	case atom.P, atom.Div, atom.Section, atom.Blockquote, atom.Tr, atom.Table, atom.Hr,
		atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6, atom.Figure, atom.Figcaption:
		w.newline()
		w.children(n)
		w.newline()
	default:
		w.children(n)
	}
}

// flow joins the lines of a paragraph. Chinese has no space between them.
func (w *textWriter) flow(s string) string {
	var b strings.Builder
	last := w.last
	runes := []rune(s)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if !unicode.IsSpace(r) {
			b.WriteRune(r)
			last = r
			continue
		}
		broken := false
		for ; i < len(runes) && unicode.IsSpace(runes[i]); i++ {
			broken = broken || runes[i] == '\n'
		}
		i--
		if last == 0 || last == '\n' || last == ' ' {
			continue
		}
		if broken && (last > 0x2e80 || i+1 < len(runes) && runes[i+1] > 0x2e80) {
			continue
		}
		b.WriteByte(' ')
		last = ' '
	}
	return b.String()
}

func rawText(n *html.Node) string {
	var b strings.Builder
	for d := range n.Descendants() {
		if d.Type == html.TextNode {
			b.WriteString(d.Data)
		}
	}
	return b.String()
}
