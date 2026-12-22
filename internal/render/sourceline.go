package render

import (
	"sort"
	"strconv"

	"github.com/yuin/goldmark/ast"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

// sourceLineAttr records which markdown line a preview block came from, so
// the editor and the preview can be scrolled together.
const sourceLineAttr = "data-line"

// sourceLines tags block elements with the 1-based line they start on.
//
// Only the preview gets these: they mean nothing outside the app, and
// published HTML should carry nothing the author did not write.
type sourceLines struct{}

func (sourceLines) Transform(doc *ast.Document, reader text.Reader, _ parser.Context) {
	src := reader.Source()
	starts := []int{0}
	for i, c := range src {
		if c == '\n' {
			starts = append(starts, i+1)
		}
	}
	lineOf := func(off int) int {
		return sort.Search(len(starts), func(i int) bool { return starts[i] > off })
	}

	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering || !tagsSourceLine(n.Kind()) {
			return ast.WalkContinue, nil
		}
		off := n.Pos()
		if off < 0 && n.Lines().Len() > 0 {
			off = n.Lines().At(0).Start
		}
		if off >= 0 {
			n.SetAttributeString(sourceLineAttr, []byte(strconv.Itoa(lineOf(off))))
		}
		return ast.WalkContinue, nil
	})
}

// tagsSourceLine lists the blocks whose renderers write out attributes.
// Fenced code is left out on purpose: the highlighter treats any attribute
// on it as replacing the info string's options.
func tagsSourceLine(k ast.NodeKind) bool {
	switch k {
	case ast.KindParagraph, ast.KindHeading, ast.KindBlockquote,
		ast.KindList, ast.KindListItem, ast.KindThematicBreak,
		east.KindTable, east.KindTableRow, kindMathBlock:
		return true
	}
	return false
}
