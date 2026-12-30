package render

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/JohannesKaufmann/dom"
	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// A markdown table cell is one line of inline text. The browser is under no
// such limit: Enter, a paste or a list puts blocks into a cell, and the
// converter then drops the table and keeps only its text. prepareTables
// rewrites cells into what markdown can hold, with <br> between lines.
func prepareTables(doc *html.Node) {
	for _, t := range dom.FindAllNodes(doc, func(n *html.Node) bool { return n.DataAtom == atom.Table }) {
		// Inner tables are flattened along with the cell they are in.
		if closest(t.Parent, isCell) != nil {
			continue
		}
		cells := dom.FindAllNodes(t, func(n *html.Node) bool {
			return isCell(n) && closest(n.Parent, isCell) == nil
		})
		hasHeader := false
		for _, c := range cells {
			hasHeader = hasHeader || c.DataAtom == atom.Th
			setAlign(c)
			flattenCell(c)
			escapeCodePipes(c, false)
		}
		// A table from a spreadsheet has no header, and markdown cannot do
		// without: its first row is one, rather than an empty row above it.
		if len(cells) > 0 && !hasHeader {
			for c := cells[0].Parent.FirstChild; c != nil; c = c.NextSibling {
				if c.DataAtom == atom.Td {
					c.Data, c.DataAtom = "th", atom.Th
				}
			}
		}
	}
}

func isCell(n *html.Node) bool { return n.DataAtom == atom.Td || n.DataAtom == atom.Th }

// closest is n or the nearest node above it that matches.
func closest(n *html.Node, match func(*html.Node) bool) *html.Node {
	for ; n != nil; n = n.Parent {
		if match(n) {
			return n
		}
	}
	return nil
}

var textAlignRe = regexp.MustCompile(`(?i)(?:^|;)\s*text-align\s*:\s*(left|center|right)\b`)

// setAlign copies the alignment from the style, where rendering and the
// editor put it, to the attribute the converter reads.
func setAlign(cell *html.Node) {
	m := textAlignRe.FindStringSubmatch(dom.GetAttributeOr(cell, "style", ""))
	if m == nil {
		return
	}
	attrs := cell.Attr[:0]
	for _, a := range cell.Attr {
		if a.Key != "align" {
			attrs = append(attrs, a)
		}
	}
	cell.Attr = append(attrs, html.Attribute{Key: "align", Val: strings.ToLower(m[1])})
}

// cellBlocks are the elements that start a line of their own.
var cellBlocks = map[atom.Atom]bool{
	atom.P: true, atom.Div: true, atom.Ul: true, atom.Ol: true, atom.Li: true,
	atom.Blockquote: true, atom.Pre: true, atom.Hr: true,
	atom.H1: true, atom.H2: true, atom.H3: true, atom.H4: true, atom.H5: true, atom.H6: true,
	atom.Table: true, atom.Thead: true, atom.Tbody: true, atom.Tfoot: true, atom.Tr: true,
	atom.Caption: true, atom.Dl: true, atom.Dt: true, atom.Dd: true,
}

func flattenCell(cell *html.Node) {
	var lines [][]*html.Node
	var line []*html.Node
	end := func() {
		if !blank(line) {
			lines = append(lines, line)
		}
		line = nil
	}

	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			_, drawn := dom.GetAttribute(c, SourceAttr)
			switch {
			case drawn:
				line = append(line, c)
			case c.DataAtom == atom.Br:
				// An empty line is meant when it is between others.
				if line == nil {
					line = []*html.Node{{Type: html.TextNode}}
				}
				lines = append(lines, line)
				line = nil
			case cellBlocks[c.DataAtom]:
				end()
				if c.DataAtom == atom.Li {
					line = []*html.Node{{Type: html.TextNode, Data: listMark(c)}}
				}
				walk(c)
				end()
			case isCell(c):
				// Of a table inside this one: its columns become words apart.
				if len(line) > 0 {
					line = append(line, &html.Node{Type: html.TextNode, Data: " "})
				}
				walk(c)
			default:
				line = append(line, c)
			}
		}
	}
	walk(cell)
	end()
	for len(lines) > 0 && blank(lines[len(lines)-1]) {
		lines = lines[:len(lines)-1]
	}

	for _, l := range lines {
		for _, n := range l {
			if n.Parent != nil {
				n.Parent.RemoveChild(n)
			}
		}
	}
	for cell.FirstChild != nil {
		cell.RemoveChild(cell.FirstChild)
	}
	for i, l := range lines {
		if i > 0 {
			cell.AppendChild(&html.Node{Type: html.ElementNode, Data: "br", DataAtom: atom.Br})
		}
		for _, n := range l {
			cell.AppendChild(n)
		}
	}
}

func listMark(li *html.Node) string {
	if li.Parent == nil || li.Parent.DataAtom != atom.Ol {
		return "• "
	}
	n := 1
	for s := li.PrevSibling; s != nil; s = s.PrevSibling {
		if s.DataAtom == atom.Li {
			n++
		}
	}
	return strconv.Itoa(n) + ". "
}

// blank reports whether nothing in the line would show.
func blank(line []*html.Node) bool {
	for _, n := range line {
		if strings.Trim(dom.CollectText(n), " \t\r\n\u00a0\u200b") != "" {
			return false
		}
		if shows(n) {
			return false
		}
	}
	return true
}

// shows reports whether n is or holds something visible that is not text.
func shows(n *html.Node) bool {
	if _, drawn := dom.GetAttribute(n, SourceAttr); drawn || n.DataAtom == atom.Img || n.DataAtom == atom.Input {
		return true
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if shows(c) {
			return true
		}
	}
	return false
}

// escapeCodePipes escapes | inside code, which is written out as it is. In a
// table it would end the cell even there.
func escapeCodePipes(n *html.Node, inCode bool) {
	if _, drawn := dom.GetAttribute(n, SourceAttr); drawn {
		return
	}
	inCode = inCode || n.DataAtom == atom.Code
	if inCode && n.Type == html.TextNode {
		n.Data = strings.ReplaceAll(n.Data, "|", `\|`)
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		escapeCodePipes(c, inCode)
	}
}

// renderCellBreak keeps a line break inside a cell as HTML, since a real one
// would end the row.
func renderCellBreak(_ converter.Context, w converter.Writer, n *html.Node) converter.RenderStatus {
	if closest(n.Parent, isCell) == nil {
		return converter.RenderTryNext
	}
	w.WriteString("<br>")
	return converter.RenderSuccess
}
