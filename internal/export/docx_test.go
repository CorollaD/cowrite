package export

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"regexp"
	"strings"
	"testing"
)

// open reads a generated document's main part, which also proves the zip
// is well formed: Word rejects the whole file otherwise.
func open(t *testing.T, data []byte) (string, []string) {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("not a readable zip: %v", err)
	}
	var names []string
	var doc string
	for _, f := range zr.File {
		names = append(names, f.Name)
		if f.Name != "word/document.xml" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open document.xml: %v", err)
		}
		b, _ := io.ReadAll(rc)
		rc.Close()
		doc = string(b)
	}
	if doc == "" {
		t.Fatal("document.xml missing")
	}
	if err := xml.Unmarshal([]byte(doc), new(struct {
		XMLName xml.Name
	})); err != nil {
		t.Fatalf("document.xml is not well-formed: %v", err)
	}
	return doc, names
}

var textRe = regexp.MustCompile(`<w:t[^>]*>([^<]*)</w:t>`)

func plainText(doc string) string {
	var sb strings.Builder
	for _, m := range textRe.FindAllStringSubmatch(doc, -1) {
		sb.WriteString(m[1])
		sb.WriteString(" ")
	}
	return sb.String()
}

func TestDOCXHasRequiredParts(t *testing.T) {
	data, err := DOCX("<h1>标题</h1><p>正文</p>", "标题")
	if err != nil {
		t.Fatalf("DOCX: %v", err)
	}
	_, names := open(t, data)

	// Word refuses to open a package missing any of these.
	for _, want := range []string{
		"[Content_Types].xml", "_rels/.rels",
		"word/document.xml", "word/styles.xml",
	} {
		found := false
		for _, n := range names {
			if n == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("missing required part %q", want)
		}
	}
}

func TestDOCXPreservesStructure(t *testing.T) {
	html := `<h1>一级</h1><h2>二级</h2>` +
		`<p>这段有<strong>加粗</strong>和<em>斜体</em>以及<code>代码</code>。</p>` +
		`<ul><li>第一项</li><li>第二项</li></ul>` +
		`<blockquote><p>引用</p></blockquote>` +
		`<pre><code>func main() {}</code></pre>`

	data, err := DOCX(html, "t")
	if err != nil {
		t.Fatalf("DOCX: %v", err)
	}
	doc, _ := open(t, data)

	for name, want := range map[string]string{
		"heading 1":  `w:val="Heading1"`,
		"heading 2":  `w:val="Heading2"`,
		"bold":       `<w:b/>`,
		"italic":     `<w:i/>`,
		"monospace":  `Consolas`,
		"quote":      `w:val="Quote"`,
		"code block": `w:val="Code"`,
		"list":       `ListParagraph`,
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("%s not represented in the document", name)
		}
	}

	text := plainText(doc)
	for _, want := range []string{"一级", "二级", "加粗", "斜体", "第一项", "引用", "func main()"} {
		if !strings.Contains(text, want) {
			t.Errorf("text %q was dropped", want)
		}
	}
}

// Angle brackets and ampersands in prose must not corrupt the XML.
func TestDOCXEscapesMarkupCharacters(t *testing.T) {
	data, err := DOCX(`<p>a &lt; b &amp; c &gt; d</p>`, "t")
	if err != nil {
		t.Fatalf("DOCX: %v", err)
	}
	doc, _ := open(t, data)
	if !strings.Contains(doc, "&lt;") || !strings.Contains(doc, "&amp;") {
		t.Errorf("special characters were not escaped: %s", doc)
	}
}

func TestDOCXHandlesEmptyDocument(t *testing.T) {
	data, err := DOCX("", "t")
	if err != nil {
		t.Fatalf("DOCX: %v", err)
	}
	doc, _ := open(t, data)
	// An empty body is invalid; there must be at least one paragraph.
	if !strings.Contains(doc, "<w:p>") {
		t.Error("empty input produced a document with no paragraph")
	}
}

func TestDOCXKeepsTableText(t *testing.T) {
	data, err := DOCX(
		`<table><tr><th>列A</th><th>列B</th></tr><tr><td>1</td><td>2</td></tr></table>`, "t")
	if err != nil {
		t.Fatalf("DOCX: %v", err)
	}
	doc, _ := open(t, data)
	text := plainText(doc)
	for _, want := range []string{"列A", "列B", "1", "2"} {
		if !strings.Contains(text, want) {
			t.Errorf("table cell %q was dropped", want)
		}
	}
}

func TestDOCXKeepsNestedListItemsApart(t *testing.T) {
	data, err := DOCX("<ul><li>父项\n<ul>\n<li>子项一</li>\n<li>子项<b>二</b></li>\n</ul>\n</li><li><p>甲</p><pre><code>a\nb</code></pre></li></ul>", "t")
	if err != nil {
		t.Fatal(err)
	}
	doc, _ := open(t, data)
	var got []string
	for _, p := range strings.Split(doc, "</w:p>") {
		if s := strings.Join(strings.Fields(plainText(p)), " "); s != "" {
			got = append(got, s)
		}
	}
	want := []string{"父项", "子项一", "子项 二", "甲", "a", "b"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("paragraphs = %q, want %q", got, want)
	}
}

// Styles that no relationship points to are ignored by Word, which showed
// every heading as plain text, and pictures and formulas were left out.
func TestDOCXStylesAndPictures(t *testing.T) {
	const png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="
	data, err := DOCX(`<h1>题</h1><p>看<img src="data:image/png;base64,`+png+`" alt="一&amp;二"></p>`+
		`<p><img src="gone.png" alt="丢了"></p><p>式<span data-md="$x^2$"><svg></svg></span></p>`+
		`<div data-md="a&#10;b"><svg></svg></div><dl><dt>词</dt><dd>义</dd></dl><div>散的 <b>字</b></div>`+
		`<ul><li><input type="checkbox" checked disabled> 做完</li></ul>`, "t")
	if err != nil {
		t.Fatal(err)
	}
	rels, doc := readPart(t, data, "word/_rels/document.xml.rels"), readPart(t, data, "word/document.xml")
	for _, want := range []string{`Target="styles.xml"`, `Target="media/image1.png"`} {
		if !strings.Contains(rels, want) {
			t.Errorf("relationships lack %s", want)
		}
	}
	if len(readPart(t, data, "word/media/image1.png")) == 0 {
		t.Error("no picture in the file")
	}
	for _, want := range []string{`r:embed="rIdImage1"`, "一&amp;二", "[丢了]", "$x^2$", ">a<", ">b<", ">词<", ">义<", ">散的 <", "☑"} {
		if !strings.Contains(doc, want) {
			t.Errorf("document lacks %q", want)
		}
	}
}

func readPart(t *testing.T, data []byte, name string) string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	f, err := zr.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
