package workspace

import "testing"

func TestEditImages(t *testing.T) {
	up := func(src string) string {
		if src == "https://x/y.png" {
			return src
		}
		return "<" + src + ">"
	}
	for in, want := range map[string]string{
		"![a](images/a.png) 和 ![](b.png \"题\")":      "![a](<images/a.png>) 和 ![](<b.png> \"题\")",
		"![](<有 空格.png>)":                            "![](<有 空格.png>)",
		"![](a(1).png)":                              "![](<a(1).png>)",
		"[![图](a.png)](https://x)":                   "[![图](<a.png>)](https://x)",
		`<img src="a&amp;b.png" alt="" width="50%">`: `<img src="<a&b.png>" alt="" width="50%">`,
		"[ref]: a.png\n[page]: a.md":                 "[ref]: <a.png>\n[page]: a.md",
		"![](https://x/y.png)":                       "![](https://x/y.png)",
		"[链接](a.png)":                                "[链接](a.png)",
		"```\n![](a.png)\n```\n![](b.png)":           "```\n![](a.png)\n```\n![](<b.png>)",
	} {
		if got := EditImages(in, up); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}
