package render

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// update regenerates the golden files: go test ./internal/render -update
var update = os.Getenv("UPDATE_GOLDEN") != ""

func goldenPath(name string) string {
	return filepath.Join("testdata", name)
}

// checkGolden compares output against a recorded file so that rendering
// changes have to be reviewed deliberately rather than slipping through.
func checkGolden(t *testing.T, name, got string) {
	t.Helper()
	path := goldenPath(name)
	if update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatalf("write golden: %v", err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden %s (run with UPDATE_GOLDEN=1 to create): %v", path, err)
	}
	if got != string(want) {
		t.Errorf("output differs from %s\n--- got ---\n%s\n--- want ---\n%s",
			path, got, want)
	}
}

func loadInput(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(goldenPath(name))
	if err != nil {
		t.Fatalf("read input: %v", err)
	}
	return string(data)
}

func TestRenderPreviewGolden(t *testing.T) {
	r := New()
	res, err := r.Render(loadInput(t, "kitchen-sink.md"), ProfilePreview, "default")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	checkGolden(t, "kitchen-sink.preview.html", res.HTML)

	if res.CSS == "" {
		t.Error("preview profile must carry the theme stylesheet")
	}
}

func TestRenderWeChatGolden(t *testing.T) {
	r := New()
	res, err := r.Render(loadInput(t, "kitchen-sink.md"), ProfileWeChat, "default")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	checkGolden(t, "kitchen-sink.wechat.html", res.HTML)
}

// The rules that make output survive WeChat's editor.
func TestWeChatSanitizerRules(t *testing.T) {
	r := New()
	res, err := r.Render(loadInput(t, "kitchen-sink.md"), ProfileWeChat, "default")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	out := res.HTML

	if strings.Contains(out, "<div") {
		t.Error("<div> must be rewritten to <section>")
	}
	if !strings.Contains(out, "<section") {
		t.Error("expected a <section> wrapper")
	}
	if strings.Contains(out, "class=") || strings.Contains(out, " id=") {
		t.Error("class/id attributes must be stripped after inlining")
	}
	if strings.Contains(out, "<style") {
		t.Error("<style> blocks must be removed; WeChat drops them")
	}
	if !strings.Contains(out, "style=") {
		t.Error("theme CSS must be inlined onto elements")
	}
}

func TestWeChatDropsDisallowedCSS(t *testing.T) {
	// position/float are unreliable in WeChat and must not be emitted.
	got := filterStyle("color: red; position: absolute; float: left; font-size: 16px")
	if strings.Contains(got, "position") || strings.Contains(got, "float") {
		t.Errorf("disallowed properties survived: %q", got)
	}
	if !strings.Contains(got, "color") || !strings.Contains(got, "font-size") {
		t.Errorf("allowed properties were dropped: %q", got)
	}
}

func TestWeChatStripsScriptsAndHandlers(t *testing.T) {
	out, err := sanitizeWeChat(
		`<html><body><div onclick="steal()">hi</div>` +
			`<script>bad()</script><a href="javascript:x()">link</a></body></html>`)
	if err != nil {
		t.Fatalf("sanitizeWeChat: %v", err)
	}
	for _, bad := range []string{"<script", "onclick", "javascript:"} {
		if strings.Contains(out, bad) {
			t.Errorf("%q survived sanitizing: %s", bad, out)
		}
	}
}

func TestCodeHighlightingIsInline(t *testing.T) {
	r := New()
	res, err := r.Render("```go\nfunc main() {}\n```\n", ProfilePreview, "default")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	// Chroma must emit inline styles, or highlighting is lost once the
	// stylesheet is stripped by a target like WeChat.
	if !strings.Contains(res.HTML, "style=") {
		t.Errorf("expected inline highlight styles, got: %s", res.HTML)
	}
	if strings.Contains(res.HTML, `class="chroma`) {
		t.Error("chroma emitted classes; it must be configured with WithClasses(false)")
	}
}

func TestFrontMatterIsNotRendered(t *testing.T) {
	r := New()
	res, err := r.Render("---\ntitle: Hidden\n---\n\n# Visible\n", ProfilePreview, "default")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if strings.Contains(res.HTML, "Hidden") {
		t.Errorf("front matter leaked into output: %s", res.HTML)
	}
	if !strings.Contains(res.HTML, "Visible") {
		t.Errorf("body missing: %s", res.HTML)
	}
}

func TestThemesAvailable(t *testing.T) {
	list := Themes()
	if len(list) < 2 {
		t.Fatalf("expected at least 2 themes, got %d", len(list))
	}
	if list[0].ID != "default" {
		t.Errorf("default theme should sort first, got %q", list[0].ID)
	}
	for _, th := range list {
		if th.CSS == "" {
			t.Errorf("theme %q has no CSS", th.ID)
		}
	}
}

func TestUnknownThemeFallsBack(t *testing.T) {
	r := New()
	res, err := r.Render("# x\n", ProfilePreview, "no-such-theme")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if res.Theme != "default" {
		t.Errorf("expected fallback to default, got %q", res.Theme)
	}
}

func TestPreviewTagsSourceLines(t *testing.T) {
	r := New()
	md := "---\ntitle: x\n---\n\n# Head\n\npara\n\n- a\n- b\n\n```go\nx := 1\n```\n\n> q\n"
	res, err := r.Render(md, ProfilePreview, "default")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	for _, want := range []string{
		`<h1 id="head" data-line="5">`,
		`<p data-line="7">`,
		`<ul data-line="9">`,
		`<li data-line="10">`,
		`<blockquote data-line="16">`,
	} {
		if !strings.Contains(res.HTML, want) {
			t.Errorf("preview missing %s\n%s", want, res.HTML)
		}
	}
	if strings.Contains(res.HTML, `<pre data-line`) {
		t.Errorf("fenced code must not be tagged:\n%s", res.HTML)
	}

	for _, p := range []Profile{ProfileWeChat, ProfileGeneric} {
		out, err := r.Render(md, p, "default")
		if err != nil {
			t.Fatalf("Render %s: %v", p, err)
		}
		if strings.Contains(out.HTML, "data-line") {
			t.Errorf("%s output must not carry source lines", p)
		}
	}
}

// WeChat collapses whitespace and strips form controls, so code layout and
// task state have to be written out as content.
func TestWeChatKeepsCodeLayoutAndTasks(t *testing.T) {
	r := New()
	for _, lang := range []string{"go", ""} {
		res, err := r.Render("```"+lang+"\nif x {\n    a  b\n\n\tc\n}\n```\n", ProfileWeChat, "")
		if err != nil {
			t.Fatal(err)
		}
		text := stripTags(strings.ReplaceAll(res.HTML, "<br/>", "|"))
		if want := "if\u00a0x\u00a0{|\u00a0\u00a0\u00a0\u00a0a\u00a0\u00a0b||\u00a0\u00a0\u00a0\u00a0c|}"; strings.TrimSpace(text) != want {
			t.Errorf("lang %q: code reads %q, want %q", lang, text, want)
		}
		if strings.Contains(res.HTML, "flex") {
			t.Errorf("lang %q: flex layout survived", lang)
		}
	}
	res, err := r.Render("- [x] 完成\n- [ ] 待办\n", ProfileWeChat, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.HTML, "☑ 完成") || !strings.Contains(res.HTML, "☐ 待办") {
		t.Errorf("task state lost: %s", res.HTML)
	}
}

// Arrowheads are markers referred to by id, which must survive cleaning.
func TestWeChatDiagramKeepsArrowheads(t *testing.T) {
	res, err := New().Render("```mermaid\ngraph LR;\n A --> B;\n```\n", ProfileWeChat, "")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`svg\+xml;base64,([^"]+)`).FindStringSubmatch(res.HTML)
	if m == nil {
		t.Fatalf("no diagram: %s", res.HTML)
	}
	svg, err := base64.StdEncoding.DecodeString(m[1])
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range regexp.MustCompile(`url\(#([^)]+)\)`).FindAllStringSubmatch(string(svg), -1) {
		if !strings.Contains(string(svg), `id="`+ref[1]+`"`) {
			t.Errorf("reference to missing #%s", ref[1])
		}
	}
}

// WeChat's draft/add API mangles quoted font-family entities, inter-tag
// newlines, relative em units, negative margins, raw <pre>, and bare list text.
func TestWeChatDraftFormattingHardening(t *testing.T) {
	r := New()
	md := strings.Join([]string{
		"# 主标题",
		"",
		"第一行",
		"第二行",
		"hello",
		"world",
		"",
		"- [x] 已完成",
		"- [ ] 未完成",
		"",
		"- 一级",
		"  - 二级",
		"",
		"> 引用文字",
		"",
		"```go",
		"func f() {",
		"\treturn",
		"}",
		"```",
		"",
		"| 左 | 中 | 右 |",
		"|:---|:---:|---:|",
		"| a | b | c |",
		"",
		`![图](a.png "图注")`,
		"",
		"正文[^1]",
		"",
		"[^1]: 脚注说明",
		"",
	}, "\n")

	styleAttrRe := regexp.MustCompile(`style="([^"]*)"`)
	for _, th := range []string{"default", "serif", "clean"} {
		res, err := r.Render(md, ProfileWeChat, th)
		if err != nil {
			t.Fatalf("theme %s: %v", th, err)
		}
		out := res.HTML
		if strings.Contains(out, "\n") {
			t.Errorf("theme %s: raw newline survived in WeChat HTML", th)
		}
		if strings.Contains(out, "<pre") {
			t.Errorf("theme %s: <pre> should be rewritten to <section> for WeChat", th)
		}
		if strings.Contains(out, "color: #fff") {
			t.Errorf("theme %s: chroma white whitespace span survived", th)
		}
		if strings.Contains(out, "footnote-backref") || strings.Contains(out, "↩") {
			t.Errorf("theme %s: dead footnote backref survived", th)
		}
		if !strings.Contains(out, "第一行第二行") {
			t.Errorf("theme %s: CJK soft break was not joined cleanly: %s", th, out)
		}
		if !strings.Contains(out, "hello world") {
			t.Errorf("theme %s: Latin soft break was not joined with space: %s", th, out)
		}
		if !strings.Contains(out, "list-style-type: none") {
			t.Errorf("theme %s: task list should suppress bullet marker", th)
		}
		if !strings.Contains(out, "text-align: center") || !strings.Contains(out, "text-align: right") {
			t.Errorf("theme %s: table column alignment lost", th)
		}
		if !strings.Contains(out, `<section style="overflow-x: auto;`) {
			t.Errorf("theme %s: table not wrapped in scrollable section", th)
		}
		for _, m := range styleAttrRe.FindAllStringSubmatch(out, -1) {
			st := m[1]
			if strings.Contains(st, "&#34;") || strings.Contains(st, "&#39;") {
				t.Errorf("theme %s: escaped quote in style attribute: %q", th, st)
			}
			if strings.Contains(st, "background: none") || strings.Contains(st, "color: inherit") || strings.Contains(st, "border: 0") {
				t.Errorf("theme %s: unnormalized CSS shorthand in style: %q", th, st)
			}
			if strings.Contains(st, "margin: -") {
				t.Errorf("theme %s: negative margin survived: %q", th, st)
			}
		}
	}
}
