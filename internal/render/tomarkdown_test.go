package render

import (
	"strings"
	"testing"
)

// Round trip: markdown the app renders must convert back to equivalent
// markdown, or switching modes would quietly rewrite the file.
func TestMarkdownRoundTrip(t *testing.T) {
	r := New()
	src := "# 标题\n\n这是**加粗**和*斜体*。\n\n- 第一项\n- 第二项\n\n> 引用\n"

	res, err := r.Render(src, ProfileGeneric, "default")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	back, err := ToMarkdown(res.HTML)
	if err != nil {
		t.Fatalf("ToMarkdown: %v", err)
	}
	for _, want := range []string{"# 标题", "**加粗**", "第一项", "第二项", "> 引用"} {
		if !strings.Contains(back, want) {
			t.Errorf("round trip lost %q:\n%s", want, back)
		}
	}
}

func TestToMarkdownHandlesEmptyInput(t *testing.T) {
	got, err := ToMarkdown("")
	if err != nil {
		t.Fatalf("ToMarkdown: %v", err)
	}
	if strings.TrimSpace(got) != "" {
		t.Errorf("empty input produced %q", got)
	}
}

// Colour and size have no markdown syntax, so they must survive as inline
// HTML or formatting applied in rich text vanishes on save.
func TestToMarkdownKeepsColourAndSize(t *testing.T) {
	got, err := ToMarkdown(`<p>普通<span style="color: rgb(208, 49, 45);">红色</span>` +
		`<span style="font-size: 20px; background-color: #fff3a3">大号高亮</span></p>`)
	if err != nil {
		t.Fatalf("ToMarkdown: %v", err)
	}
	for _, want := range []string{
		`<span style="color: rgb(208, 49, 45)">红色</span>`,
		`font-size: 20px`, `background-color: #fff3a3`, "大号高亮",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("lost %q:\n%s", want, got)
		}
	}
}

// Text pasted from a web page arrives wrapped in spans full of layout CSS.
// Only styles the publish pipeline honours may reach the file.
func TestToMarkdownDropsJunkStyles(t *testing.T) {
	got, err := ToMarkdown(`<p><span style="position: absolute; line-height: 1.4; margin: 0">纯文字</span></p>`)
	if err != nil {
		t.Fatalf("ToMarkdown: %v", err)
	}
	if strings.Contains(got, "<span") {
		t.Errorf("a span with nothing worth keeping should unwrap:\n%s", got)
	}
	if !strings.Contains(got, "纯文字") {
		t.Errorf("text was dropped:\n%s", got)
	}
}

func TestToMarkdownKeepsFormattingInsideColour(t *testing.T) {
	got, err := ToMarkdown(`<p><span style="color: red"><strong>重点</strong></span></p>`)
	if err != nil {
		t.Fatalf("ToMarkdown: %v", err)
	}
	if !strings.Contains(got, "**重点**") || !strings.Contains(got, `color: red`) {
		t.Errorf("bold inside colour should stay markdown bold:\n%s", got)
	}
}

func TestToMarkdownKeepsUnderlineStrikeAndTables(t *testing.T) {
	got, err := ToMarkdown(`<p><u>下划线</u> 和 <del>删除线</del></p>` +
		`<table><thead><tr><th>列A</th><th>列B</th></tr></thead>` +
		`<tbody><tr><td>1</td><td>2</td></tr></tbody></table>`)
	if err != nil {
		t.Fatalf("ToMarkdown: %v", err)
	}
	for _, want := range []string{"<u>下划线</u>", "~~删除线~~", "| 列A", "| 1"} {
		if !strings.Contains(got, want) {
			t.Errorf("lost %q:\n%s", want, got)
		}
	}
}

// A style value that could close the attribute must not be written into
// the markdown, where it would become live HTML.
func TestFilterStyleRejectsAttributeBreakout(t *testing.T) {
	got := FilterStyle(`color: red"><script>x</script>; font-size: 18px`)
	if strings.ContainsAny(got, `"<>`) {
		t.Errorf("unsafe value kept: %q", got)
	}
	if got != "font-size: 18px" {
		t.Errorf("FilterStyle = %q, want only the safe declaration", got)
	}
}

// Chrome writes font-family with double-quoted names; rejecting the quotes
// silently dropped every font chosen in the rich-text toolbar.
func TestToMarkdownKeepsQuotedFontFamily(t *testing.T) {
	got, err := ToMarkdown(`<p><span style="font-family: &quot;Kaiti SC&quot;, KaiTi, serif;">楷体</span></p>`)
	if err != nil {
		t.Fatalf("ToMarkdown: %v", err)
	}
	want := `<span style="font-family: 'Kaiti SC', KaiTi, serif">楷体</span>`
	if !strings.Contains(got, want) {
		t.Errorf("font-family lost:\n%s\nwant %s", got, want)
	}
}

func TestToMarkdownMapsLegacyFontTag(t *testing.T) {
	got, err := ToMarkdown(`<p><font color="#1565c0">蓝字</font></p>`)
	if err != nil {
		t.Fatalf("ToMarkdown: %v", err)
	}
	if !strings.Contains(got, `<span style="color: #1565c0">蓝字</span>`) {
		t.Errorf("legacy <font> not mapped:\n%s", got)
	}
}

// Formatting kept in the file is only useful if it reaches the reader, so
// a coloured, resized span must come through the WeChat pipeline intact.
func TestStyledSpanSurvivesWeChatExport(t *testing.T) {
	r := New()
	md := `正文<span style="color: #d0312d; font-size: 20px">强调</span><u>下划线</u>`
	res, err := r.Render(md, ProfileWeChat, "default")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	for _, want := range []string{"color: #d0312d", "font-size: 20px", "强调", "<u>"} {
		if !strings.Contains(res.HTML, want) {
			t.Errorf("WeChat output lost %q:\n%s", want, res.HTML)
		}
	}
}

// Whatever the rich-text editor shows must come back as the markdown it was
// made from, or merely editing a sentence would destroy the rest.
func TestRichTextRoundTrip(t *testing.T) {
	r := New()
	for name, md := range map[string]string{
		"inline math":   "行内 $x_1^2 + y_1$ 公式\n",
		"display math":  "$$\n\\begin{matrix} a & b \\\\ c & d \\end{matrix}\n$$\n",
		"leading minus": "$$\na\n- b\n$$\n",
		"mermaid":       "```mermaid\ngraph TD;\n A[开始] --> B[结束];\n```\n",
		"code language": "```go\nfunc main() { x := \"<a>\" }\n```\n",
		"task list":     "- [ ] 待办\n- [x] 完成\n",
		"footnote":      "脚注[^1]和[^2]\n\n[^1]: 内容 **粗**\n\n[^2]: 另一个\n",
		"currency":      "价格 $5 到 $10\n",
		"video":         "前\n\n<video src=\"a.mp4\" controls></video>\n\n后\n",
		"iframe":        "<iframe src=\"https://example.com/\"></iframe>\n",
		"comment":       "前\n\n<!-- 待办 \"x\" -->\n\n后\n",
		"details":       "<details>\n<summary>更多</summary>\n\n里面 **粗**\n\n</details>\n",
		"centred":       "<p align=\"center\"><img src=\"a.png\" width=\"200\"></p>\n",
		"stray end tag": "<center>文</center></div>后\n",
		"kept tags":     "H<sub>2</sub>O、x<sup>2</sup>、<mark>标</mark>、<kbd>Ctrl</kbd> 和 <u>线</u>\n",
		"other tags":    "<ruby>漢<rt>kan</rt></ruby>，见<a id=\"x\"></a>这里<!-- 注 -->\n",
		"in a quote":    "> 引\n> \n> <center>\n> 文\n> </center>\n",
		"definitions":   "术语\n: 解释\n: 又一个\n\n别的\n\n: 第一段\n  \n  第二段\n",
	} {
		res, err := r.Render(md, ProfileRich, "")
		if err != nil {
			t.Fatalf("%s: Render: %v", name, err)
		}
		back, err := ToMarkdown(res.HTML)
		if err != nil {
			t.Fatalf("%s: ToMarkdown: %v", name, err)
		}
		if back != md {
			t.Errorf("%s:\n got %q\nwant %q", name, back, md)
		}
	}
}

// Saving from rich text used to put an empty line before every nested list,
// spacing the published list out.
func TestNestedListsStayTight(t *testing.T) {
	r := New()
	for _, md := range []string{
		"- 一\n  - 二\n    - 三\n- 四\n",
		"1. 一\n   - 二\n   - 三\n2. 四\n",
		"- [ ] 一\n  - [x] 二\n",
		"- 一 **粗** `码`\n  1. 二\n  2. 三\n",
	} {
		res, err := r.Render(md, ProfileRich, "")
		if err != nil {
			t.Fatal(err)
		}
		if got, err := ToMarkdown(res.HTML); err != nil || got != md {
			t.Errorf("got  %q (%v)\nwant %q", got, err, md)
		}
	}
}

// A line break between Chinese characters is no space, but turned into one
// when the article was saved from rich text, and was published as such.
func TestSoftBreaksBetweenChinese(t *testing.T) {
	r := New()
	for md, want := range map[string]string{
		"甲行\n乙行\n":         "甲行乙行\n",
		"甲**粗**\n乙行\n":     "甲**粗**乙行\n",
		"foo\nbar\n":       "foo bar\n",
		"```\n甲\n乙\n```\n": "```\n甲\n乙\n```\n",
		"- 甲\n  乙\n- 丙\n":  "- 甲乙\n- 丙\n",
	} {
		res, err := r.Render(md, ProfileRich, "")
		if err != nil {
			t.Fatal(err)
		}
		if got, err := ToMarkdown(res.HTML); err != nil || got != want {
			t.Errorf("got  %q (%v)\nwant %q", got, err, want)
		}
	}
}
