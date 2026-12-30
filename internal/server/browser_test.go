package server

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/corollad/cowrite/internal/publish/browser"
	"github.com/corollad/cowrite/internal/store"
)

type fakeBrowser struct {
	jobs []browser.Job
	res  *browser.Result
	err  error
}

func (f *fakeBrowser) Fill(_ context.Context, job browser.Job) (*browser.Result, error) {
	f.jobs = append(f.jobs, job)
	return f.res, f.err
}

func (e *testEnv) records(id string) []store.PublishRecord {
	e.t.Helper()
	return decode[[]store.PublishRecord](e.t, e.do("GET", "/api/posts/"+id+"/publishes", nil, nil))
}

func TestPublishWithBrowser(t *testing.T) {
	e := newTestEnv(t)
	fake := &fakeBrowser{res: &browser.Result{Missing: []string{"b.png"}, Notes: []string{"n"}}}
	e.srv.browser = fake
	pic := picture(t, 30)
	e.write("posts/a/one.md", "# 一\n\n字 [链接](https://x.y)\n\n![](images/a.png \"图注\")\n\n![](gone.png)\n\n| 甲 | 乙 |\n|---|---|\n| 1 | 2 |\n")
	e.write("posts/a/images/a.png", string(pic))
	e.sync()
	id := e.items()["一"].ID
	send := func(code int, platform string, form browser.Form) string {
		t.Helper()
		rec := e.do("POST", "/api/posts/"+id+"/publish/browser", browserPublishRequest{Platform: platform, Form: form}, nil)
		if rec.Code != code {
			t.Fatalf("%s %s: %d %s", platform, form, rec.Code, rec.Body)
		}
		return rec.Body.String()
	}

	send(400, "zhihu", browser.Note)
	send(400, "douyin", "video")
	if got := send(400, "douyin", browser.Article); !strings.Contains(got, "必须有封面") {
		t.Error(got)
	}
	if len(fake.jobs) != 0 || len(e.records(id)) != 0 {
		t.Fatalf("something was sent: %v", fake.jobs)
	}

	if got := send(200, "xiaohongshu", browser.Article); !strings.Contains(got, `"missing":["gone.png","b.png"]`) || !strings.Contains(got, `"notes":["n"]`) {
		t.Error(got)
	}
	job := fake.jobs[0]
	if job.Title != "一" || strings.Contains(job.HTML, "<h1") || !strings.Contains(job.HTML, "<table>") || !strings.Contains(job.HTML, `href="https://x.y"`) ||
		!strings.Contains(job.HTML, "<p>cowrite-image-0001</p><p>图注</p>") || len(job.Images) != 1 || string(job.Images[0].Data) != string(pic) {
		t.Errorf("job = %+v", job)
	}
	if r := e.records(id); len(r) != 1 || r[0].Status != "filled" || r[0].Platform != "xiaohongshu" || r[0].RemoteURL != "" {
		t.Errorf("records = %+v", r)
	}

	// Douyin shows a fault in place of a table.
	e.addCover(id, pic)
	send(200, "douyin", browser.Article)
	job = fake.jobs[1]
	if strings.Contains(job.HTML, "<table") || strings.Contains(job.HTML, "<a ") || !strings.Contains(job.HTML, "<p>甲 | 乙</p><p>1 | 2</p>") || job.Cover == nil {
		t.Errorf("job = %+v", job)
	}

	// The cover is the picture of the text, so it goes out once.
	send(200, "douyin", browser.Note)
	job = fake.jobs[2]
	if len(job.Images) != 1 || job.HTML != "" || job.Text != "字 链接\n图注\n甲 乙\n1 2" {
		t.Errorf("job = %+v", job)
	}
	if info := e.publishInfo(id); info.NoteImages != 1 || info.NoteLength != 15 {
		t.Errorf("info = %+v", info)
	}

	// A custom title overrides the article's title without touching the body.
	rec := e.do("POST", "/api/posts/"+id+"/publish/browser", browserPublishRequest{Platform: "xiaohongshu", Form: browser.Note, Title: " 短标题 "}, nil)
	if rec.Code != 200 {
		t.Fatalf("custom title: %d %s", rec.Code, rec.Body)
	}
	if job := fake.jobs[3]; job.Title != "短标题" || job.Text != "字 链接\n图注\n甲 乙\n1 2" {
		t.Errorf("custom title job = %+v", job)
	}

	// Having to sign in is not a failed try; this is.
	fake.res, fake.err = nil, &browser.Attention{}
	send(409, "douyin", browser.Note)
	if n := len(e.records(id)); n != 4 {
		t.Errorf("%d records", n)
	}
	fake.err = errors.New("坏了")
	send(502, "douyin", browser.Note)
	if r := e.records(id); len(r) != 5 || !slices.ContainsFunc(r, func(r store.PublishRecord) bool { return r.Error == "坏了" }) {
		t.Errorf("records = %+v", r)
	}
}

func TestCompose(t *testing.T) {
	e := newTestEnv(t)
	c, err := e.srv.compose("第一行\n第二行 with\nenglish\n\n1. 一\n2. 二\n   - 子\n\n- [ ] 待办\n- [x] 完成\n\n"+
		"行内 $a^2$ 式[^1]\n\n$$\nx=1\n$$\n\n```mermaid\ngraph TD\nA-->B\n```\n\n```go\na\n中\nb\n```\n\n[^1]: 注\n", "", e.dir, false)
	if err != nil {
		t.Fatal(err)
	}
	const want = "第一行第二行 with english\n1. 一\n2. 二\n• 子\n• ☐ 待办\n• ☑ 完成\n行内 a^2 式[1]\n" +
		"cowrite-image-0001\ncowrite-image-0002\na\n中\nb\n1. 注"
	if c.Text != want {
		t.Errorf("text = %q\nwant   %q", c.Text, want)
	}
	if strings.Contains(c.HTML, "<svg") || strings.Contains(c.HTML, "第一行\n") || !strings.Contains(c.HTML, "a\n中\nb") {
		t.Errorf("html = %s", c.HTML)
	}
	for _, i := range c.Images {
		if i.Type != "image/svg+xml" || !strings.Contains(string(i.Data), `xmlns="http://www.w3.org/2000/svg"`) {
			t.Errorf("%s: %.200s", i.Name, i.Data)
		}
	}
	if len(c.Images) != 2 {
		t.Errorf("%d images", len(c.Images))
	}
}
