package render

import (
	"strings"
	"testing"
)

func TestDisplayMathRendersToSVG(t *testing.T) {
	r := New()
	res, err := r.Render("公式如下：\n\n$$E = mc^2$$\n", ProfilePreview, "default")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if !strings.Contains(res.HTML, "<svg") {
		t.Errorf("display math was not rendered: %s", res.HTML)
	}
	if strings.Contains(res.HTML, "$$") {
		t.Errorf("math delimiters left in output: %s", res.HTML)
	}
}

func TestInlineMathRendersToSVG(t *testing.T) {
	r := New()
	res, err := r.Render("变量 $x^2$ 在这里。\n", ProfilePreview, "default")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if !strings.Contains(res.HTML, "cw-math-inline") {
		t.Errorf("inline math was not rendered: %s", res.HTML)
	}
}

func TestMermaidRendersToSVG(t *testing.T) {
	r := New()
	md := "```mermaid\ngraph TD;\n A[开始] --> B[结束];\n```\n"
	res, err := r.Render(md, ProfilePreview, "default")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if !strings.Contains(res.HTML, "<svg") {
		t.Errorf("mermaid was not rendered: %s", res.HTML)
	}
	if !strings.Contains(res.HTML, "cw-diagram") {
		t.Error("diagram wrapper missing")
	}
}

// A diagram that will not lay out is still the author's content and must
// not disappear.
func TestUnrenderableMermaidKeepsSource(t *testing.T) {
	r := New()
	md := "```mermaid\n!!! this is not a valid diagram !!!\n```\n"
	res, err := r.Render(md, ProfilePreview, "default")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if !strings.Contains(res.HTML, "not a valid diagram") {
		t.Errorf("source was dropped on failure: %s", res.HTML)
	}
}

func TestUnrenderableMathKeepsSource(t *testing.T) {
	r := New()
	res, err := r.Render(`$\thisCommandDoesNotExist{`+"\n", ProfilePreview, "default")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if !strings.Contains(res.HTML, "thisCommandDoesNotExist") {
		t.Errorf("source was dropped on failure: %s", res.HTML)
	}
}

// A dollar sign in prose or code is not math.
func TestDollarsOutsideMathAreLeftAlone(t *testing.T) {
	r := New()
	res, err := r.Render("价格是 $100 到 $200 之间。\n\n```sh\necho $HOME\n```\n",
		ProfilePreview, "default")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if !strings.Contains(res.HTML, "$HOME") {
		t.Errorf("shell variable was mangled: %s", res.HTML)
	}
}

func TestBlocksAreCached(t *testing.T) {
	r := New()
	md := "```mermaid\ngraph TD;\n A-->B;\n```\n"

	first, err := r.Render(md, ProfilePreview, "default")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	second, err := r.Render(md, ProfilePreview, "default")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if first.HTML != second.HTML {
		t.Error("cached render differs from the first")
	}
	if len(r.cache.m) == 0 {
		t.Error("nothing was cached; preview would re-render on every keystroke")
	}
}

// WeChat's editor drops inline <svg>, so formulas must travel as images
// or the article publishes with them missing.
func TestWeChatConvertsSVGToImage(t *testing.T) {
	r := New()
	res, err := r.Render("$$E = mc^2$$\n", ProfileWeChat, "default")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if strings.Contains(res.HTML, "<svg") {
		t.Error("inline SVG survived into WeChat output")
	}
	if !strings.Contains(res.HTML, "data:image/svg+xml;base64,") {
		t.Errorf("formula did not become an image: %s", res.HTML)
	}
}

// Preview keeps inline SVG: it is smaller and sharper than a data URI.
func TestPreviewKeepsInlineSVG(t *testing.T) {
	r := New()
	res, err := r.Render("$$x^2$$\n", ProfilePreview, "default")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if !strings.Contains(res.HTML, "<svg") {
		t.Error("preview should keep inline SVG")
	}
}

// Two amounts in one line are money, not a formula between them, and a
// dollar sign inside a tag belongs to the tag.
func TestCurrencyAndAttributesAreNotMath(t *testing.T) {
	r := New()
	for _, md := range []string{
		"价格是 $100 到 $200 之间。",
		"花了$5，省了$3。",
		"it costs $5 and $10 more",
		"[链接](https://example.com/?a=$x&b=$y)",
	} {
		res, err := r.Render(md, ProfileGeneric, "default")
		if err != nil {
			t.Fatalf("Render: %v", err)
		}
		if strings.Contains(res.HTML, "<svg") {
			t.Errorf("%q was turned into math: %.200s", md, res.HTML)
		}
	}
	res, err := r.Render("设 $a$ 和 $b_1 + c$，共 $5。", ProfileGeneric, "default")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if n := strings.Count(res.HTML, "cw-math-inline"); n != 2 {
		t.Errorf("rendered %d formulas, want 2", n)
	}
	if !strings.Contains(res.HTML, "$5") {
		t.Error("the trailing amount was lost")
	}
}

func TestMathEdgeCases(t *testing.T) {
	r := New()
	for _, c := range []struct {
		name, md string
		drawn    int
		contains string
	}{
		{"unclosed block leaves the article alone", "$$\nE = mc^2\n\n# 标题\n", 0, "<h1"},
		{"display within a paragraph", "如 $$x^2$$ 所示\n", 1, "所示"},
		{"display starting mid-line", "如 $$\nx^2\n$$ 所示\n", 1, "所示"},
		{"block in a quote", "> $$\n> x^2\n> $$\n", 1, "<blockquote"},
		{"block in a list", "- 项\n\n  $$\n  x^2\n  $$\n", 1, "<li"},
		{"escaped dollar", "\\$x$ 不是公式\n", 0, "$x$"},
		{"unrenderable block", "$$\n\\nope{\n$$\n", 0, "\\nope{"},
		{"code span", "`$x$`\n", 0, "$x$"},
		{"table cell", "| a |\n|---|\n| $x$ |\n", 1, "<td"},
	} {
		res, err := r.Render(c.md, ProfileGeneric, "")
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if n := strings.Count(res.HTML, "<svg"); n != c.drawn {
			t.Errorf("%s: drew %d formulas, want %d: %.300s", c.name, n, c.drawn, res.HTML)
		}
		if !strings.Contains(res.HTML, c.contains) {
			t.Errorf("%s: missing %q: %.300s", c.name, c.contains, res.HTML)
		}
		if strings.Contains(res.HTML, sourceAttr) {
			t.Errorf("%s: published HTML carries editor data", c.name)
		}
	}
}
