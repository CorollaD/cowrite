package render

import (
	"strings"
	"testing"
)

func TestImageCaptionAndSize(t *testing.T) {
	r := New()
	for _, c := range []struct {
		name, md string
		profile  Profile
		has, not []string
	}{
		{"title becomes a caption", `![图](a.png "一<二")`, ProfilePreview,
			[]string{`<p class="cw-caption">一&lt;二</p>`}, nil},
		{"no title, no caption", `![图](a.png)`, ProfilePreview, nil, []string{"cw-caption", "cw-figure"}},
		{"inside a sentence", `看 ![图](a.png "一") 这里`, ProfilePreview, nil, []string{`class="cw-caption"`}},
		{"sized", `<img src="a.png" alt="图" title="一" width="50%">`, ProfilePreview,
			[]string{`<img src="a.png"`, `class="cw-figure"`, `data-line="1"`, `width="50%"`, `<p class="cw-caption">一</p>`}, nil},
		{"rich text keeps the title on the image", `![图](a.png "一")`, ProfileRich,
			[]string{`title="一"`}, []string{"cw-caption"}},
		{"sized in rich text", `<img src="a.png" alt="" width="50%">`, ProfileRich,
			[]string{`<p><img src="a.png" alt="" width="50%"></p>`}, nil},
		{"wechat", `<img src="a.png" alt="" title="一" width="50%">`, ProfileWeChat,
			[]string{"width: 50%", "text-align: center", "一</p>"}, []string{"cw-caption", "cw-figure"}},
	} {
		res, err := r.Render(c.md+"\n", c.profile, "")
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		for _, want := range c.has {
			if !strings.Contains(res.HTML, want) {
				t.Errorf("%s: missing %q in %s", c.name, want, res.HTML)
			}
		}
		for _, bad := range c.not {
			if strings.Contains(res.HTML, bad) {
				t.Errorf("%s: unexpected %q in %s", c.name, bad, res.HTML)
			}
		}
	}
}

func TestSizedImageRoundTrip(t *testing.T) {
	r := New()
	for _, md := range []string{
		"<img src=\"images/a b.png\" alt=\"图\" title=\"说 &#34;明&#34;\" width=\"50%\">\n",
		"前\n\n<img src=\"a.png\" alt=\"\" width=\"25%\">\n\n后\n",
		"![图](a.png \"说明\")\n",
	} {
		res, err := r.Render(md, ProfileRich, "")
		if err != nil {
			t.Fatal(err)
		}
		got, err := ToMarkdown(res.HTML)
		if err != nil {
			t.Fatal(err)
		}
		if got != md {
			t.Errorf("got  %q\nwant %q", got, md)
		}
	}
	got, _ := ToMarkdown(`<p><img src="a.png" alt="" width="640"></p>`)
	if got != "![](a.png)\n" {
		t.Errorf("a pixel width was kept: %q", got)
	}
}
