// Package export renders a post into the file formats people send to
// other people: Word documents and PDFs alongside markdown and HTML.
package export

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"strings"

	"golang.org/x/net/html"
)

// DOCX builds a Word document from rendered HTML. Pictures are taken from
// data URIs; any other is named in the text, as are formulas and diagrams,
// which are written as the markdown they were drawn from.
//
// A .docx is a zip of OOXML parts, so it is written directly rather than
// through a library: the ones available either only find-and-replace in an
// existing template, or are licensed in a way that would relicense this
// project.
func DOCX(htmlStr, title string) ([]byte, error) {
	doc, err := html.Parse(strings.NewReader(htmlStr))
	if err != nil {
		return nil, fmt.Errorf("parse html: %w", err)
	}

	var body strings.Builder
	media := &docxMedia{}
	walkDocx(doc, &body, blockCtx{media: media})
	if strings.TrimSpace(body.String()) == "" {
		body.WriteString(docxPara("", runProps{}))
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	parts := map[string]string{
		"word/_rels/document.xml.rels": media.rels(),
		"[Content_Types].xml":          contentTypes,
		"_rels/.rels":                  rootRels,
		"word/styles.xml":              docxStyles,
		"word/document.xml": xmlHeader +
			`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"` +
			` xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"` +
			` xmlns:wp="http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing">` +
			`<w:body>` + body.String() +
			`<w:sectPr><w:pgSz w:w="11906" w:h="16838"/>` +
			`<w:pgMar w:top="1440" w:right="1440" w:bottom="1440" w:left="1440"/></w:sectPr>` +
			`</w:body></w:document>`,
	}
	for i, m := range media.files {
		parts["word/media/"+mediaName(i, m.ext)] = string(m.data)
	}
	for name, content := range parts {
		w, err := zw.Create(name)
		if err != nil {
			return nil, fmt.Errorf("write %s: %w", name, err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			return nil, fmt.Errorf("write %s: %w", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		return nil, fmt.Errorf("finish docx: %w", err)
	}
	return buf.Bytes(), nil
}

type runProps struct {
	bold   bool
	italic bool
	mono   bool
}

type blockCtx struct {
	style string // paragraph style id
	runs  runProps
	list  bool
	depth int // of lists it is in
	media *docxMedia
}

// walkDocx turns the HTML tree into OOXML paragraphs. Text and inline
// elements between blocks become a paragraph of their own.
func walkDocx(n *html.Node, out *strings.Builder, ctx blockCtx) {
	text := &html.Node{Type: html.ElementNode, Data: "p"}
	flush := func() {
		if strings.TrimSpace(collectText(text)) != "" {
			trimEnds(text)
			out.WriteString(docxParaRich(text, ctx))
		}
		text = &html.Node{Type: html.ElementNode, Data: "p"}
	}
	var next *html.Node
	for c := n.FirstChild; c != nil; c = next {
		next = c.NextSibling
		if c.Type != html.ElementNode {
			if c.Type == html.TextNode {
				n.RemoveChild(c)
				text.AppendChild(c)
			}
			continue
		}
		_, drawn := sourceOf(c)
		switch {
		case drawn && c.Data == "div":
			flush()
			docxCode(collectText(c), out)
			continue
		case drawn:
			n.RemoveChild(c)
			text.AppendChild(c)
			continue
		}
		switch c.Data {
		case "h1", "h2", "h3", "h4", "h5", "h6":
			flush()
			out.WriteString(docxPara(collectText(c), runProps{}, "Heading"+string(c.Data[1])))
		case "p", "dt", "summary", "figcaption":
			flush()
			out.WriteString(docxParaRich(c, ctx))
		case "li":
			flush()
			walkDocx(c, out, blockCtx{runs: ctx.runs, list: true, depth: ctx.depth, media: ctx.media})
		case "blockquote":
			flush()
			walkDocx(c, out, blockCtx{style: "Quote", runs: ctx.runs, media: ctx.media})
		case "pre":
			flush()
			docxCode(collectText(c), out)
		case "hr":
			flush()
			out.WriteString(docxPara("", runProps{}))
		case "table":
			flush()
			// Tables degrade to one paragraph per row; a real w:tbl is
			// more markup than this is worth for an export.
			walkDocxTable(c, out)
		case "ul", "ol", "dd":
			flush()
			inner := ctx
			inner.depth++
			walkDocx(c, out, inner)
		case "html", "head", "body", "div", "section", "article", "main", "header", "footer",
			"aside", "nav", "address", "center", "figure", "details", "dl":
			flush()
			walkDocx(c, out, ctx)
		case "script", "style", "title", "template":
		default:
			n.RemoveChild(c)
			text.AppendChild(c)
		}
	}
	flush()
}

func docxCode(text string, out *strings.Builder) {
	for _, line := range strings.Split(text, "\n") {
		out.WriteString(docxPara(line, runProps{mono: true}, "Code"))
	}
}

// sourceOf is the markdown a formula or diagram was drawn from.
func sourceOf(n *html.Node) (string, bool) { return attr(n, "data-md") }

func attr(n *html.Node, key string) (string, bool) {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val, true
		}
	}
	return "", false
}

// trimEnds drops the line breaks of the source around the text of an item.
func trimEnds(n *html.Node) {
	if c := n.FirstChild; c != nil && c.Type == html.TextNode {
		c.Data = strings.TrimLeft(c.Data, "\n")
	}
	if c := n.LastChild; c != nil && c.Type == html.TextNode {
		c.Data = strings.TrimRight(c.Data, "\n")
	}
}

// docxMedia collects the pictures of a document.
type docxMedia struct {
	files []struct {
		ext  string
		data []byte
	}
}

func mediaName(i int, ext string) string { return fmt.Sprintf("image%d.%s", i+1, ext) }

func (m *docxMedia) rels() string {
	var sb strings.Builder
	sb.WriteString(xmlHeader + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rIdStyles" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>`)
	for i, f := range m.files {
		fmt.Fprintf(&sb, `<Relationship Id="rIdImage%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/%s"/>`,
			i+1, mediaName(i, f.ext))
	}
	sb.WriteString(`</Relationships>`)
	return sb.String()
}

// Sizes in a document are in EMU: 9525 to a pixel, and this many to the
// width of the text and to most of the height of a page.
const (
	emuPerPixel = 9525
	maxEMUWidth = 5731510
	maxEMUTall  = 8000000
)

// run adds a picture to the document and returns the run that shows it.
func (m *docxMedia) run(img *html.Node) (string, bool) {
	src, _ := attr(img, "src")
	head, body, ok := strings.Cut(src, ";base64,")
	if m == nil || !ok || !strings.HasPrefix(head, "data:image/") {
		return "", false
	}
	data, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		return "", false
	}
	size, ext, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || size.Width <= 0 || size.Height <= 0 {
		return "", false // a format Word would not show either
	}
	w, h := float64(size.Width*emuPerPixel), float64(size.Height*emuPerPixel)
	scale := min(1, maxEMUWidth/w, maxEMUTall/h)
	cx, cy := int(w*scale), int(h*scale)

	m.files = append(m.files, struct {
		ext  string
		data []byte
	}{ext, data})
	id := len(m.files)
	alt, _ := attr(img, "alt")
	return fmt.Sprintf(`<w:r><w:drawing><wp:inline distT="0" distB="0" distL="0" distR="0">`+
		`<wp:extent cx="%[2]d" cy="%[3]d"/><wp:docPr id="%[1]d" name="Picture %[1]d" descr="%[4]s"/>`+
		`<a:graphic xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main">`+
		`<a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/picture">`+
		`<pic:pic xmlns:pic="http://schemas.openxmlformats.org/drawingml/2006/picture">`+
		`<pic:nvPicPr><pic:cNvPr id="%[1]d" name="Picture %[1]d"/><pic:cNvPicPr/></pic:nvPicPr>`+
		`<pic:blipFill><a:blip r:embed="rIdImage%[1]d"/><a:stretch><a:fillRect/></a:stretch></pic:blipFill>`+
		`<pic:spPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="%[2]d" cy="%[3]d"/></a:xfrm>`+
		`<a:prstGeom prst="rect"><a:avLst/></a:prstGeom></pic:spPr>`+
		`</pic:pic></a:graphicData></a:graphic></wp:inline></w:drawing></w:r>`,
		id, cx, cy, escapeXML(alt)), true
}

// imageText stands in for a picture that cannot be shown.
func imageText(img *html.Node) string {
	if alt, _ := attr(img, "alt"); strings.TrimSpace(alt) != "" {
		return "[" + strings.TrimSpace(alt) + "]"
	}
	return "[image]"
}

// checkbox is a task's box, whose state would be lost with the element.
func checkbox(input *html.Node) string {
	if t, _ := attr(input, "type"); t != "checkbox" {
		return ""
	}
	if _, done := attr(input, "checked"); done {
		return "☑"
	}
	return "☐"
}

func walkDocxTable(n *html.Node, out *strings.Builder) {
	var rows func(*html.Node)
	rows = func(x *html.Node) {
		for c := x.FirstChild; c != nil; c = c.NextSibling {
			if c.Type != html.ElementNode {
				continue
			}
			if c.Data == "tr" {
				var cells []string
				for td := c.FirstChild; td != nil; td = td.NextSibling {
					if td.Type == html.ElementNode && (td.Data == "td" || td.Data == "th") {
						// One paragraph per row, so a line break in a cell
						// is only a space.
						cells = append(cells, strings.ReplaceAll(collectText(td), "\n", " "))
					}
				}
				out.WriteString(docxPara(strings.Join(cells, "  |  "), runProps{}))
				continue
			}
			rows(c)
		}
	}
	rows(n)
}

// docxParaRich keeps inline emphasis inside a paragraph.
func docxParaRich(n *html.Node, ctx blockCtx) string {
	var runs strings.Builder
	var walk func(*html.Node, runProps)
	walk = func(x *html.Node, rp runProps) {
		for c := x.FirstChild; c != nil; c = c.NextSibling {
			switch c.Type {
			case html.TextNode:
				if c.Data != "" {
					runs.WriteString(docxRun(c.Data, rp))
				}
			case html.ElementNode:
				if md, ok := sourceOf(c); ok {
					runs.WriteString(docxRun(md, runProps{mono: true}))
					continue
				}
				next := rp
				switch c.Data {
				case "img":
					if run, ok := ctx.media.run(c); ok {
						runs.WriteString(run)
					} else {
						runs.WriteString(docxRun(imageText(c), rp))
					}
					continue
				case "input":
					if box := checkbox(c); box != "" {
						runs.WriteString(docxRun(box, rp))
					}
					continue
				case "strong", "b":
					next.bold = true
				case "em", "i":
					next.italic = true
				case "code":
					next.mono = true
				case "br":
					runs.WriteString(`<w:r><w:br/></w:r>`)
					continue
				}
				walk(c, next)
			}
		}
	}
	walk(n, ctx.runs)
	if runs.Len() == 0 {
		return ""
	}

	style := ctx.style
	if ctx.list {
		style = "ListParagraph"
	}
	return `<w:p>` + paraProps(style, ctx.depth) + runs.String() + `</w:p>`
}

func docxPara(text string, rp runProps, style ...string) string {
	st := ""
	if len(style) > 0 {
		st = style[0]
	}
	return `<w:p>` + paraProps(st, 0) + docxRun(text, rp) + `</w:p>`
}

// paraProps indents a paragraph by how many lists it is in.
func paraProps(style string, depth int) string {
	if style == "" && depth == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString(`<w:pPr>`)
	if style != "" {
		sb.WriteString(`<w:pStyle w:val="` + style + `"/>`)
	}
	if depth > 0 {
		fmt.Fprintf(&sb, `<w:ind w:left="%d"/>`, 720*depth)
	}
	sb.WriteString(`</w:pPr>`)
	return sb.String()
}

func docxRun(text string, rp runProps) string {
	var props strings.Builder
	if rp.bold || rp.italic || rp.mono {
		props.WriteString(`<w:rPr>`)
		if rp.bold {
			props.WriteString(`<w:b/>`)
		}
		if rp.italic {
			props.WriteString(`<w:i/>`)
		}
		if rp.mono {
			props.WriteString(`<w:rFonts w:ascii="Consolas" w:hAnsi="Consolas"/>`)
		}
		props.WriteString(`</w:rPr>`)
	}
	// xml:space preserve keeps the spaces around inline emphasis.
	return `<w:r>` + props.String() +
		`<w:t xml:space="preserve">` + escapeXML(text) + `</w:t></w:r>`
}

func collectText(n *html.Node) string {
	var sb strings.Builder
	var walk func(*html.Node)
	walk = func(x *html.Node) {
		if x.Type == html.TextNode {
			sb.WriteString(x.Data)
		}
		if x.Type == html.ElementNode {
			if md, ok := sourceOf(x); ok {
				sb.WriteString(md)
				return
			}
			switch x.Data {
			case "br":
				sb.WriteString("\n")
			case "img":
				sb.WriteString(imageText(x))
			case "input":
				sb.WriteString(checkbox(x))
			}
		}
		for c := x.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return sb.String()
}

func escapeXML(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}

const xmlHeader = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"

const contentTypes = xmlHeader + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
<Default Extension="xml" ContentType="application/xml"/>
<Default Extension="png" ContentType="image/png"/>
<Default Extension="jpeg" ContentType="image/jpeg"/>
<Default Extension="gif" ContentType="image/gif"/>
<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>
<Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/>
</Types>`

const rootRels = xmlHeader + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>
</Relationships>`

const docxStyles = xmlHeader + `<w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
<w:docDefaults><w:rPrDefault><w:rPr>
<w:rFonts w:ascii="Calibri" w:hAnsi="Calibri" w:eastAsia="SimSun"/>
<w:sz w:val="22"/></w:rPr></w:rPrDefault></w:docDefaults>
<w:style w:type="paragraph" w:default="1" w:styleId="Normal"><w:name w:val="Normal"/></w:style>
<w:style w:type="paragraph" w:styleId="Heading1"><w:name w:val="heading 1"/>
<w:pPr><w:spacing w:before="320" w:after="160"/></w:pPr>
<w:rPr><w:b/><w:sz w:val="40"/></w:rPr></w:style>
<w:style w:type="paragraph" w:styleId="Heading2"><w:name w:val="heading 2"/>
<w:pPr><w:spacing w:before="280" w:after="140"/></w:pPr>
<w:rPr><w:b/><w:sz w:val="32"/></w:rPr></w:style>
<w:style w:type="paragraph" w:styleId="Heading3"><w:name w:val="heading 3"/>
<w:pPr><w:spacing w:before="240" w:after="120"/></w:pPr>
<w:rPr><w:b/><w:sz w:val="26"/></w:rPr></w:style>
<w:style w:type="paragraph" w:styleId="Heading4"><w:name w:val="heading 4"/>
<w:rPr><w:b/><w:sz w:val="24"/></w:rPr></w:style>
<w:style w:type="paragraph" w:styleId="Heading5"><w:name w:val="heading 5"/>
<w:rPr><w:b/><w:sz w:val="22"/></w:rPr></w:style>
<w:style w:type="paragraph" w:styleId="Heading6"><w:name w:val="heading 6"/>
<w:rPr><w:b/><w:color w:val="555555"/><w:sz w:val="22"/></w:rPr></w:style>
<w:style w:type="paragraph" w:styleId="Quote"><w:name w:val="Quote"/>
<w:pPr><w:ind w:left="720"/></w:pPr><w:rPr><w:i/><w:color w:val="555555"/></w:rPr></w:style>
<w:style w:type="paragraph" w:styleId="Code"><w:name w:val="HTML Preformatted"/>
<w:pPr><w:ind w:left="360"/></w:pPr>
<w:rPr><w:rFonts w:ascii="Consolas" w:hAnsi="Consolas"/><w:sz w:val="19"/></w:rPr></w:style>
<w:style w:type="paragraph" w:styleId="ListParagraph"><w:name w:val="List Paragraph"/>
<w:pPr><w:ind w:left="720"/></w:pPr></w:style>
</w:styles>`
