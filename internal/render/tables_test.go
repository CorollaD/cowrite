package render

import (
	"strings"
	"testing"
)

func tableHTML(cell string) string {
	return "<p>前</p><table><thead><tr><th>a</th><th>b</th></tr></thead>" +
		"<tbody><tr><td>" + cell + "</td><td>z</td></tr></tbody></table><p>后</p>"
}

// A line break or a block in one cell used to turn the whole table into
// loose text on save.
func TestToMarkdownKeepsTableWhateverIsInACell(t *testing.T) {
	for _, c := range []struct{ name, cell, want string }{
		{"line break", "1<br>2", "1<br>2"},
		{"empty line between", "1<br><br>2", "1<br><br>2"},
		{"break the browser leaves at the end", "1<br>", "1"},
		{"only a break", "<br>", ""},
		{"paragraphs", "<p>1</p><p>2</p>", "1<br>2"},
		{"text then div", "1<div>2</div>", "1<br>2"},
		{"empty div", "1<div><br></div>", "1"},
		{"bullets", "<ul><li>1</li><li><b>2</b></li></ul>", "• 1<br>• **2**"},
		{"numbers", "<ol><li>1</li><li>2</li></ol>", `1\. 1<br>2. 2`},
		{"heading", "<h2>1</h2>2", "1<br>2"},
		{"quote", "<blockquote><p>1</p></blockquote>", "1"},
		{"table", "<table><tr><td>1</td><td>2</td></tr><tr><td>3</td></tr></table>", "1 2<br>3"},
		{"bold and link", `<b>1</b> <a href="https://x.y">2</a>`, "**1** [2](https://x.y)"},
		{"image", `<img src="a.png" alt="">`, "![](a.png)"},
		{"pipe", "1|2", `1\|2`},
		{"pipe in code", "<code>1|2</code>", "`1\\|2`"},
	} {
		got, err := ToMarkdown(tableHTML(c.cell))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		row := ""
		for _, l := range strings.Split(got, "\n") {
			if strings.HasSuffix(l, "| z |") {
				row = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(l, "|"), "| z |"))
			}
		}
		if row != c.want || !strings.Contains(got, "| z |") {
			t.Errorf("%s: cell is %q, want %q in:\n%s", c.name, row, c.want, got)
		}
	}
}

func TestTableSurvivesRichTextRoundTrip(t *testing.T) {
	r := New()
	const md = "| a   | b   | c    | d |\n|:----|:---:|-----:|---|\n| 1<br>2 | `p\\|q` | x\\|y | $x$ |\n"
	want := ""
	src := md
	for range 2 {
		res, err := r.Render(src, ProfileRich, "")
		if err != nil {
			t.Fatal(err)
		}
		if src, err = ToMarkdown(res.HTML); err != nil {
			t.Fatal(err)
		}
		for _, part := range []string{"1<br>2", "`p\\|q`", `x\|y`, "$x$"} {
			if !strings.Contains(src, part) {
				t.Errorf("lost %q:\n%s", part, src)
			}
		}
		delim := strings.Split(strings.Split(src, "\n")[1], "|")[1:5]
		got := ""
		for _, d := range delim {
			d = strings.TrimSpace(d)
			switch l, r := strings.HasPrefix(d, ":"), strings.HasSuffix(d, ":"); {
			case l && r:
				got += "c"
			case l:
				got += "l"
			case r:
				got += "r"
			default:
				got += "-"
			}
		}
		if got != "lcr-" {
			t.Errorf("alignment is %q, want lcr-:\n%s", got, src)
		}
		if want != "" && src != want {
			t.Errorf("second round changed the text:\n%s\nwas:\n%s", src, want)
		}
		want = src
	}
}

func TestToMarkdownTakesFirstRowAsHeader(t *testing.T) {
	got, err := ToMarkdown("<table><tr><td>a</td><td>b</td></tr><tr><td>1</td><td>2</td></tr></table>")
	if err != nil {
		t.Fatal(err)
	}
	if want := "| a | b |\n|---|---|\n| 1 | 2 |\n"; got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}
