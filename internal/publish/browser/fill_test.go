package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/gif"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// The pages stand in for those of the platforms: an editor that takes pasted
// HTML and picture files, which it uploads a moment later, and a button that
// makes its file input only when clicked.
const fakeEditor = `<!doctype html><meta charset="utf-8"><body><script>
const q = new URLSearchParams(location.search);
const make = (html, to = document.body) => { to.insertAdjacentHTML('beforeend', html); return to.lastElementChild; };
function form(old = '') {
  make('<input class="title" placeholder="请输入文章标题">');
  make('<input class="summary">');
  const body = make('<div class="body" contenteditable="true" style="min-height:50px">' + old + '</div>');
  body.onpaste = e => {
    e.preventDefault();
    if (q.has('typing')) return;
    const file = [...e.clipboardData.items].find(i => i.kind === 'file')?.getAsFile();
    if (!file) return document.execCommand('insertHTML', false, e.clipboardData.getData('text/html'));
    if (q.has('noimages')) return;
    const img = document.createElement('img');
    img.dataset.type = file.type;
    img.src = URL.createObjectURL(file);
    getSelection().getRangeAt(0).insertNode(img);
    setTimeout(() => { img.src = '/up/' + file.name; }, 300);
  };
  make('<span class="cover">点击上传封面图</span>').onclick = () => {
    const input = document.createElement('input');
    input.type = 'file';
    input.onchange = () => {
      const done = make('<button>完成</button>');
      done.onclick = () => { done.remove(); make('<img class="covered">').alt = input.files[0].name; };
    };
    input.click();
  };
}
if (q.has('login')) make('<div>扫码登录</div>');
else if (q.has('old')) form('写了一半');
else if (q.has('note')) {
  make('<input type="file" accept="video/*">');
  make('<div class="tab"><span>发布图文</span></div>').onclick = () => {
    make('<input type="file" multiple accept="image/png,image/jpeg">').onchange = e => {
      form();
      for (const f of e.target.files) make('<i class="picture"></i>').textContent = f.name;
    };
  };
} else make('<button><span>开始写作</span></button>').onclick = () => { window.opened = (window.opened || 0) + 1; setTimeout(form, 200); };
</script>`

func testBrowser(t *testing.T) (*Browser, func(query string) Platform) {
	t.Helper()
	if Name() == "" {
		t.Skip("no browser on this computer")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/up/") {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(picture(200, 200))
			return
		}
		_, _ = w.Write([]byte(fakeEditor))
	}))
	t.Cleanup(srv.Close)

	// Not t.TempDir: the browser may still be writing as it shuts down.
	dir, err := os.MkdirTemp("", "cowrite-browser")
	if err != nil {
		t.Fatal(err)
	}
	b := New(dir)
	b.args = []string{"--headless=new", "--disable-gpu"}
	t.Cleanup(func() {
		if c, err := b.attach(context.Background()); err == nil {
			_ = c.call(context.Background(), "", "Browser.close", struct{}{}, nil)
			c.close()
		}
		for range 50 {
			if os.RemoveAll(dir) == nil {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
	})
	for _, v := range []struct {
		at *time.Duration
		to time.Duration
	}{{&personLimit, 600 * time.Millisecond}, {&textLimit, 2 * time.Second}, {&imageLimit, 3 * time.Second}, {&cropDelay, 50 * time.Millisecond}} {
		old := *v.at
		*v.at = v.to
		t.Cleanup(func() { *v.at = old })
	}
	return b, func(query string) Platform {
		p := page{
			url: srv.URL + "/?" + query, enter: "开始写作", title: ".title", body: ".body",
			summary: ".summary", cover: "点击上传封面图", minImage: 100,
		}
		n := p
		n.enter, n.pictures = "发布图文", ".picture"
		return Platform{
			ID: "fake", Name: "测试", login: []string{"扫码登录"},
			Forms: map[Form]Limits{Note: {}, Article: {Summary: 30}},
			pages: map[Form]page{Note: n, Article: p},
		}
	}
}

func picture(w, h int) []byte {
	var b bytes.Buffer
	_ = png.Encode(&b, image.NewGray(image.Rect(0, 0, w, h)))
	return b.Bytes()
}

// see runs a script in the tab that shows the page with this query.
func see[T any](t *testing.T, b *Browser, query, script string) T {
	t.Helper()
	ctx := context.Background()
	c, err := b.attach(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	var all struct{ TargetInfos []target }
	if err := c.call(ctx, "", "Target.getTargets", struct{}{}, &all); err != nil {
		t.Fatal(err)
	}
	var out T
	for _, i := range all.TargetInfos {
		if !strings.HasSuffix(i.URL, "?"+query) {
			continue
		}
		var a struct{ SessionID string }
		if err := c.call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": i.TargetID, "flatten": true}, &a); err != nil {
			t.Fatal(err)
		}
		if err := (&tab{c: c, session: a.SessionID}).run(ctx, &out, "(() => "+script+")"); err != nil {
			t.Fatal(err)
		}
		return out
	}
	t.Fatalf("no tab for %q in %v", query, all.TargetInfos)
	return out
}

func TestFill(t *testing.T) {
	b, at := testBrowser(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	var anim bytes.Buffer
	if err := gif.Encode(&anim, image.NewGray(image.Rect(0, 0, 120, 120)), nil); err != nil {
		t.Fatal(err)
	}
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="80" height="60"><path d="M0 0h9v9z"/></svg>`)
	images := []Image{
		{Mark: "cowrite-image-0001", Name: "images/图 1.png", Type: "image/png", Data: picture(200, 150)},
		{Mark: "cowrite-image-0002", Name: "小.png", Type: "image/png", Data: picture(20, 20)},
		{Mark: "cowrite-image-0003", Name: "公式", Type: "image/svg+xml", Data: svg},
		{Mark: "cowrite-image-0004", Name: "坏.png", Type: "image/png", Data: []byte("no")},
		{Mark: "cowrite-image-0005", Name: "动.gif", Type: "image/gif", Data: anim.Bytes()},
	}
	job := Job{
		Form: Article, Title: "标题 <b>&\"'", Summary: "摘要",
		HTML:   "<h2>一</h2><p>前cowrite-image-0001后</p><p>cowrite-image-0002</p><p>cowrite-image-0003</p><p>cowrite-image-0004</p><p>cowrite-image-0005</p><p>末尾</p>",
		Text:   "一\n前cowrite-image-0001后\ncowrite-image-0002\ncowrite-image-0003\ncowrite-image-0004\ncowrite-image-0005\n末尾",
		Images: images, Cover: &images[0],
	}

	t.Run("article", func(t *testing.T) {
		job := job
		job.Platform = at("a=1")
		res, err := b.Fill(ctx, job)
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"小.png", "坏.png"}; !slices.Equal(res.Missing, want) {
			t.Errorf("missing %q, want %q", res.Missing, want)
		}
		if want := []string{"动图只带了第一帧"}; !slices.Equal(res.Notes, want) {
			t.Errorf("notes %q, want %q", res.Notes, want)
		}
		got := see[struct {
			Title, Summary, Text, First, Cover, HTML string
			Types                                    []string
			Opened                                   int
		}](t, b, "a=1", `{
			const body = document.querySelector('.body'), imgs = [...body.querySelectorAll('img')];
			return { title: document.querySelector('.title').value, summary: document.querySelector('.summary').value,
				text: squash(body.innerText), html: body.innerHTML, types: imgs.map(i => i.dataset.type),
				first: imgs[0]?.previousSibling?.data + '|' + imgs[0]?.nextSibling?.data,
				cover: document.querySelector('.covered')?.alt || '', opened: window.opened };
		}`)
		if got.Title != job.Title || got.Summary != "摘要" || got.Opened != 1 {
			t.Errorf("form = %+v", got)
		}
		if got.Text != "一前后末尾" || got.First != "前|后" || !strings.Contains(got.HTML, "<h2>") {
			t.Errorf("text = %+v", got)
		}
		if want := []string{"image/png", "image/png", "image/png"}; !slices.Equal(got.Types, want) {
			t.Errorf("types = %q", got.Types)
		}
		if got.Cover != "图 1.png" {
			t.Errorf("cover = %q", got.Cover)
		}
	})

	t.Run("images refused", func(t *testing.T) {
		job := job
		job.Platform, job.Cover, job.Images = at("noimages=1"), nil, images[:1]
		job.HTML, job.Text = "<p>前cowrite-image-0001后</p>", "前cowrite-image-0001后"
		res, err := b.Fill(ctx, job)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(res.Missing, []string{"images/图 1.png"}) || !slices.Equal(res.Notes, []string{"封面没有传上，要手动添加"}) {
			t.Errorf("res = %+v", res)
		}
		if got := see[string](t, b, "noimages=1", `document.querySelector('.body').innerText`); got != "前后" {
			t.Errorf("text = %q", got)
		}
	})

	t.Run("typed if not pasted", func(t *testing.T) {
		job := job
		job.Platform, job.Cover, job.Images = at("typing=1"), &images[0], nil
		job.HTML, job.Text = "<p>正文</p>", "正文"
		if res, err := b.Fill(ctx, job); err != nil || len(res.Notes)+len(res.Missing) != 0 {
			t.Fatalf("%+v, %v", res, err)
		}
		if got := see[string](t, b, "typing=1", `document.querySelector('.body').innerText.trim()`); got != "正文" {
			t.Errorf("text = %q", got)
		}
	})

	t.Run("note", func(t *testing.T) {
		job := Job{Platform: at("note=1"), Form: Note, Title: "标题", Text: "一\n二", Images: []Image{images[0], images[3], images[2]}}
		// Notes are pasted as plain text, which this editor does not take.
		res, err := b.Fill(ctx, job)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(res.Missing, []string{"坏.png"}) || len(res.Notes) != 0 {
			t.Errorf("res = %+v", res)
		}
		got := see[[]string](t, b, "note=1", `[...document.querySelectorAll('.picture')].map(i => i.textContent).concat(document.querySelector('.title').value, squash(document.querySelector('.body').innerText))`)
		if want := []string{"图 1.png", "公式.png", "标题", "一二"}; !slices.Equal(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	})

	t.Run("left for the person", func(t *testing.T) {
		var attention *Attention
		job := job
		job.Platform = at("login=1")
		tabs := 0
		for range 2 { // the second try uses the tab of the first
			if _, err := b.Fill(ctx, job); !errors.As(err, &attention) || !strings.Contains(err.Error(), "还没有登录测试") {
				t.Fatalf("err = %v", err)
			}
			c, _ := b.attach(ctx)
			var all struct{ TargetInfos []target }
			_ = c.call(ctx, "", "Target.getTargets", struct{}{}, &all)
			c.close()
			if tabs == 0 {
				tabs = len(all.TargetInfos)
			} else if len(all.TargetInfos) != tabs {
				t.Errorf("%d tabs, then %d", tabs, len(all.TargetInfos))
			}
		}
		job.Platform = at("old=1")
		if _, err := b.Fill(ctx, job); !errors.As(err, &attention) || !strings.Contains(err.Error(), "已经有没发布的内容") {
			t.Errorf("err = %v", err)
		}
		if got := see[string](t, b, "old=1", `document.querySelector('.body').innerText + document.querySelector('.title').value`); got != "写了一半" {
			t.Errorf("what was there became %q", got)
		}
	})
}

// The page reads what is sent to it by these names.
func TestImageJSON(t *testing.T) {
	raw, _ := json.Marshal(Image{Mark: "m", Name: "n", Type: "t", Data: []byte("d")})
	if string(raw) != `{"name":"n","type":"t","data":"ZA=="}` {
		t.Error(string(raw))
	}
}
