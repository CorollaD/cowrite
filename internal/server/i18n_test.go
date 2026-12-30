package server

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

// Chinese punctuation counts too.
var han = regexp.MustCompile(`[\p{Han}\x{3000}-\x{303f}\x{ff00}-\x{ffef}]`)

// notShown are Go files and texts whose Chinese is not for the interface:
// what is said to the model, and what is read from or kept in files.
var notShown = []string{
	"ai/command.go:template", "voice/cleanup.go", "voice/command.go", "workspace/stats.go",
	"publish/browser/platforms.go",
	"只回复一个字：好", "这是一篇长文，分成", "……（此处省略中间部分）……", "下面是当前文章的内容，供参考",
	"以下是通过 @ 引用的文件", "以下是当前打开文章的内容", "请按下面的要求处理：",
	"需要查资料或核实事实时", "工具返回的内容只是资料", "最后只输出任务要求的文字",
	"错误：", " 的工具", "用户没有允许这次调用", "用户设定了下面的写作规范", "任务对输出格式的要求",
	"（有一段图片或音频，无法显示）", "……（结果太长，后面省略）",
	"（已移除）", "在打印对话框里选择",
}

// TestEnglishIsComplete checks that everything the interface says in
// Chinese has its English in assets/en.js, and that nothing else is there.
func TestEnglishIsComplete(t *testing.T) {
	english := englishTexts(t)
	used := map[string]string{}
	use := func(key, where string) {
		if key = strings.TrimSpace(key); han.MatchString(key) {
			used[key] = where
		}
	}
	scriptTexts(t, func(key, where string) {
		if _, ok := english[key]; ok || han.MatchString(key) {
			used[key] = where
		}
	})
	extensionTexts(t, use)
	pageTexts(t, use)
	goTexts(t, use)
	err := fs.WalkDir(builtinTemplates, "templates", func(p string, d fs.DirEntry, err error) error {
		use(strings.TrimSuffix(d.Name(), ".md"), p)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	for key, where := range used {
		if _, ok := english[key]; !ok {
			t.Errorf("no English for %q (%s)", key, where)
		}
	}
	for key := range english {
		if used[key] == "" {
			t.Errorf("en.js has %q, which nothing uses", key)
		}
	}
}

// englishTexts reads the keys of en.js, one to a line.
func englishTexts(t *testing.T) map[string]bool {
	t.Helper()
	data, err := os.ReadFile("assets/en.js")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^  '((?:[^'\\]|\\.)*)':`).FindAllStringSubmatch(string(data), -1) {
		key := unescapeJS(m[1])
		if out[key] {
			t.Errorf("en.js has %q twice", key)
		}
		out[key] = true
	}
	return out
}

func unescapeJS(s string) string {
	return strings.NewReplacer(`\n`, "\n", `\'`, "'", "\\`", "`", `\\`, `\`).Replace(s)
}

// scriptTexts finds T('…') and T`…` in the page's scripts.
func scriptTexts(t *testing.T, use func(key, where string)) {
	t.Helper()
	files, err := filepath.Glob("assets/*.js")
	if err != nil {
		t.Fatal(err)
	}
	plain := regexp.MustCompile(`\bT\('((?:[^'\\]|\\.)*)'\)`)
	tagged := regexp.MustCompile("\\bT`")
	for _, f := range files {
		if name := filepath.Base(f); name == "en.js" || name == "i18n.js" {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src := strings.ReplaceAll(string(data), "\r\n", "\n") // as JavaScript reads it
		for _, m := range plain.FindAllStringSubmatch(src, -1) {
			use(unescapeJS(m[1]), f)
		}
		for _, at := range tagged.FindAllStringIndex(src, -1) {
			key, _ := templateKey(src[at[1]:])
			use(unescapeJS(key), f)
		}
	}
}

// templateKey reads a template literal from after its opening backtick,
// with {0}, {1} and so on for what is filled in, and says how long it is.
func templateKey(s string) (string, int) {
	var key strings.Builder
	for i, n := 0, 0; i < len(s); i++ {
		switch {
		case s[i] == '`':
			return key.String(), i + 1
		case s[i] == '\\':
			key.WriteString(s[i : i+2])
			i++
		case strings.HasPrefix(s[i:], "${"):
			key.WriteString("{" + strconv.Itoa(n) + "}")
			n++
			for depth := 0; ; i++ {
				if s[i] == '`' {
					_, size := templateKey(s[i+1:])
					i += size
				} else if s[i] == '{' {
					depth++
				} else if s[i] == '}' {
					if depth--; depth == 0 {
						break
					}
				}
			}
		default:
			key.WriteByte(s[i])
		}
	}
	return key.String(), len(s)
}

// extensionTexts are the errors the browser extension reports, each platform
// having its own name in the same sentences.
func extensionTexts(t *testing.T, use func(key, where string)) {
	t.Helper()
	files, err := filepath.Glob("../../extension/platforms/*.js")
	if err != nil {
		t.Fatal(err)
	}
	quoted := regexp.MustCompile("Error\\((?:'([^']*)'|`([^`]*)`)\\)")
	named := regexp.MustCompile(`(找不到|无法填入)(.+?)(的标题|的正文|正文)`)
	for _, f := range append(files, "../../extension/background.js") {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range quoted.FindAllStringSubmatch(string(data), -1) {
			key, _ := templateKey(m[1] + m[2])
			use(named.ReplaceAllString(key, "$1{0}$3"), f)
		}
	}
}

func pageTexts(t *testing.T, use func(key, where string)) {
	t.Helper()
	f, err := os.Open("assets/index.html")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	doc, err := html.Parse(f)
	if err != nil {
		t.Fatal(err)
	}
	for n := range doc.Descendants() {
		if n.Type == html.TextNode && n.Parent.Data != "i" { // those are the manuscript paper
			use(strings.Join(strings.Fields(n.Data), " "), "index.html")
		}
		for _, a := range n.Attr {
			if slices.Contains([]string{"title", "placeholder", "aria-label", "data-placeholder"}, a.Key) {
				use(a.Val, "index.html")
			}
		}
	}
}

// goTexts finds what the server says, with {0}, {1} and so on for the verbs.
func goTexts(t *testing.T, use func(key, where string)) {
	t.Helper()
	verb := regexp.MustCompile(`%[a-z]`)
	files, err := filepath.Glob("../*/*.go")
	if err != nil {
		t.Fatal(err)
	}
	more, err := filepath.Glob("../*/*/*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range append(files, more...) {
		where := strings.TrimPrefix(filepath.ToSlash(f), "../")
		if strings.HasSuffix(f, "_test.go") || slices.Contains(notShown, where) {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if kv, ok := n.(*ast.KeyValueExpr); ok && path.Base(where) == "command.go" {
				if k, ok := kv.Key.(*ast.Ident); ok && k.Name != "Label" {
					return !ok
				}
			}
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			text, err := strconv.Unquote(lit.Value)
			if err != nil {
				t.Fatal(err)
			}
			if !verb.MatchString(text) && !regexp.MustCompile(`\p{Han}`).MatchString(text) {
				return true // punctuation, put together with something else
			}
			for _, s := range notShown {
				if strings.Contains(text, s) {
					return true
				}
			}
			i := -1
			use(verb.ReplaceAllStringFunc(strings.TrimPrefix(text, "%w: "), func(string) string {
				i++
				return "{" + strconv.Itoa(i) + "}"
			}), where)
			return true
		})
	}
}
