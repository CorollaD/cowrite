package render

import (
	"bytes"
	"html"
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	ghtml "github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// sourceAttr carries the markdown a formula or diagram was drawn from. The
// rich-text editor shows the drawing, and ToMarkdown writes this back in
// its place; without it, saving from rich text would lose the block.
const sourceAttr = "data-md"

// blockTag opens an element holding a drawing. With keep set it also
// records the source and stops the drawing being edited piecemeal.
func blockTag(tag, class, source string, keep bool) string {
	if !keep {
		return `<` + tag + ` class="` + class + `">`
	}
	return `<` + tag + ` class="` + class + `" contenteditable="false" ` +
		sourceAttr + `="` + html.EscapeString(source) + `">`
}

// ---- mermaid ----

// mermaidBlockRe matches a mermaid code block as goldmark emits it.
var mermaidBlockRe = regexp.MustCompile(
	`(?s)<pre[^>]*>\s*<code[^>]*class="[^"]*language-mermaid[^"]*"[^>]*>(.*?)</code>\s*</pre>`)

// applyMermaid replaces mermaid sources in rendered HTML with drawings.
func (r *Renderer) applyMermaid(in string, keep bool) string {
	return mermaidBlockRe.ReplaceAllStringFunc(in, func(match string) string {
		src := unescapeCode(mermaidBlockRe.FindStringSubmatch(match)[1])
		svg, ok := r.cached("mermaid", src, func() (string, error) { return renderMermaid(src) })
		if !ok {
			// Keep the source visible: a diagram that fails to lay out is
			// still content the author wrote.
			return match
		}
		fence := "```"
		for strings.Contains(src, fence) {
			fence += "`"
		}
		md := fence + "mermaid\n" + strings.TrimSuffix(src, "\n") + "\n" + fence
		return blockTag("div", "cw-diagram", md, keep) + svg + `</div>`
	})
}

// cached returns the drawing for src, making it on first use. ok is false
// if it cannot be drawn.
func (r *Renderer) cached(kind, src string, draw func() (string, error)) (svg string, ok bool) {
	key := cacheKey(kind, src)
	if svg, ok := r.cache.get(key); ok {
		return svg, true
	}
	svg, err := draw()
	if err != nil {
		return "", false
	}
	r.cache.put(key, svg)
	return svg, true
}

// ---- math ----

// Math is parsed from the markdown rather than found in the rendered HTML:
// by then \\ has become \ and a_1*b*c has turned into emphasis, so matrices
// and many ordinary formulas could not be recovered.

var (
	kindMath      = ast.NewNodeKind("Math")
	kindMathBlock = ast.NewNodeKind("MathBlock")
)

// mathNode is a formula within a paragraph, already drawn.
type mathNode struct {
	ast.BaseInline
	source  string // as written, delimiters included
	svg     string
	display bool
}

func (n *mathNode) Kind() ast.NodeKind         { return kindMath }
func (n *mathNode) Dump(src []byte, level int) { ast.DumpHelper(n, src, level, nil, nil) }

// mathBlock is a $$...$$ formula on lines of its own.
type mathBlock struct {
	ast.BaseBlock
	closed bool
}

func (n *mathBlock) Kind() ast.NodeKind         { return kindMathBlock }
func (n *mathBlock) IsRaw() bool                { return true }
func (n *mathBlock) Dump(src []byte, level int) { ast.DumpHelper(n, src, level, nil, nil) }

// mathExt adds $...$ and $$...$$ to a goldmark pipeline.
type mathExt struct {
	r    *Renderer
	keep bool // record sources, for rich text
}

func (e mathExt) Extend(m goldmark.Markdown) {
	m.Parser().AddOptions(
		parser.WithBlockParsers(util.Prioritized(mathBlockParser{}, 90)),
		parser.WithInlineParsers(util.Prioritized(mathParser(e), 150)),
	)
	m.Renderer().AddOptions(renderer.WithNodeRenderers(util.Prioritized(mathRendererExt(e), 100)))
}

func (r *Renderer) drawMath(src string, display bool) (string, bool) {
	src = strings.TrimSpace(src)
	if src == "" {
		return "", false
	}
	kind := "math-inline"
	if display {
		kind = "math-display"
	}
	return r.cached(kind, src, func() (string, error) { return r.math.render(src, display) })
}

type mathParser mathExt

func (mathParser) Trigger() []byte { return []byte{'$'} }

// Parse reads one formula. Returning nil leaves the dollar sign as text, as
// does a formula that cannot be drawn, so prose is never swallowed.
func (p mathParser) Parse(_ ast.Node, block text.Reader, _ parser.Context) ast.Node {
	line, _ := block.PeekLine()
	if !bytes.HasPrefix(line, []byte("$$")) {
		end := inlineMathEnd(line)
		if end < 0 {
			return nil
		}
		svg, ok := p.r.drawMath(string(line[1:end]), false)
		if !ok {
			return nil
		}
		block.Advance(end + 1)
		return &mathNode{source: string(line[:end+1]), svg: svg}
	}

	startLine, startPos := block.Position()
	block.Advance(2)
	var src bytes.Buffer
	for {
		line, _ := block.PeekLine()
		if line == nil {
			break
		}
		if end := bytes.Index(line, []byte("$$")); end >= 0 {
			src.Write(line[:end])
			svg, ok := p.r.drawMath(src.String(), true)
			if !ok {
				break
			}
			block.Advance(end + 2)
			return &mathNode{source: "$$" + src.String() + "$$", svg: svg, display: true}
		}
		src.Write(line)
		block.AdvanceLine()
	}
	block.SetPosition(startLine, startPos)
	return nil
}

// inlineMathEnd returns the index of the $ closing the formula that opens
// line, or -1 if this is not a formula.
//
// It follows Pandoc's rule for telling formulas from money: the opening $
// has no space after it, and the closing $ has no space before it and no
// digit after it. So "$5 and $10" stays as written.
func inlineMathEnd(line []byte) int {
	if len(line) < 3 || util.IsSpace(line[1]) {
		return -1
	}
	for i := 1; i < len(line); i++ {
		switch line[i] {
		case '\\':
			i++ // \$ is a literal dollar inside a formula
		case '$':
			if i == 1 || util.IsSpace(line[i-1]) ||
				i+1 < len(line) && util.IsNumeric(line[i+1]) {
				return -1
			}
			return i
		}
	}
	return -1
}

// mathBlockParser takes $$...$$ standing on lines of its own, before a line
// inside it starting with - or = can be read as a list or a heading.
type mathBlockParser struct{}

func (mathBlockParser) Trigger() []byte { return []byte{'$'} }

func (mathBlockParser) Open(_ ast.Node, reader text.Reader, _ parser.Context) (ast.Node, parser.State) {
	line, seg := reader.PeekLine()
	first := bytes.TrimSpace(line)
	if !bytes.HasPrefix(first, []byte("$$")) {
		return nil, parser.NoChildren
	}
	n := &mathBlock{}
	if rest := first[2:]; bytes.Contains(rest, []byte("$$")) {
		// Opened and closed on one line; with text after it, it is part of
		// a paragraph instead.
		if bytes.Index(rest, []byte("$$")) != len(rest)-2 {
			return nil, parser.NoChildren
		}
		n.closed = true
	} else if !mathCloses(reader.Source()[seg.Stop:]) {
		return nil, parser.NoChildren
	}
	n.Lines().Append(seg)
	reader.AdvanceToEOL()
	return n, parser.NoChildren
}

// mathCloses reports whether a line ending in $$ comes before the next
// blank line, so an opening typed a moment ago does not swallow the article.
func mathCloses(rest []byte) bool {
	for line := range bytes.Lines(rest) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			return false
		}
		if i := bytes.Index(line, []byte("$$")); i >= 0 {
			return i == len(line)-2
		}
	}
	return false
}

func (mathBlockParser) Continue(node ast.Node, reader text.Reader, _ parser.Context) parser.State {
	n := node.(*mathBlock)
	if n.closed {
		return parser.Close
	}
	line, seg := reader.PeekLine()
	if util.IsBlank(line) {
		return parser.Close
	}
	n.Lines().Append(seg)
	n.closed = bytes.Contains(line, []byte("$$"))
	reader.AdvanceToEOL()
	return parser.Continue | parser.NoChildren
}

func (mathBlockParser) Close(ast.Node, text.Reader, parser.Context) {}
func (mathBlockParser) CanInterruptParagraph() bool                 { return true }
func (mathBlockParser) CanAcceptIndentedLine() bool                 { return false }

type mathRendererExt mathExt

func (e mathRendererExt) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(kindMath, e.renderInline)
	reg.Register(kindMathBlock, e.renderBlock)
}

func (e mathRendererExt) renderInline(w util.BufWriter, _ []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if entering {
		n := node.(*mathNode)
		e.write(w, n.source, n.svg, n.display)
	}
	return ast.WalkSkipChildren, nil
}

func (e mathRendererExt) renderBlock(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	src := strings.TrimSpace(string(node.Lines().Value(source)))
	_, _ = w.WriteString("<p")
	ghtml.RenderAttributes(w, node, nil)
	_ = w.WriteByte('>')
	tex := strings.TrimSuffix(strings.TrimPrefix(src, "$$"), "$$")
	if svg, ok := e.r.drawMath(tex, true); ok {
		e.write(w, src, svg, true)
	} else {
		// Cannot be drawn: leave the author's source readable.
		_, _ = w.WriteString(html.EscapeString(src))
	}
	_, _ = w.WriteString("</p>\n")
	return ast.WalkSkipChildren, nil
}

func (e mathRendererExt) write(w util.BufWriter, source, svg string, display bool) {
	class := "cw-math-inline"
	if display {
		class = "cw-math-display"
	}
	_, _ = w.WriteString(blockTag("span", class, source, e.keep) + svg + `</span>`)
}

// unescapeCode reverses the HTML escaping goldmark applies inside code.
func unescapeCode(s string) string {
	// Strip any tags chroma added inside the block first, or an escaped
	// < in the source would be taken for one.
	return html.UnescapeString(stripTags(s))
}

func stripTags(s string) string {
	var sb strings.Builder
	depth := 0
	for _, r := range s {
		switch {
		case r == '<':
			depth++
		case r == '>' && depth > 0:
			depth--
		case depth == 0:
			sb.WriteRune(r)
		}
	}
	return sb.String()
}
