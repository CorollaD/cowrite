package browser

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
	"unicode/utf8"
)

//go:embed page.js
var pageScript string

// Image is a picture to go along.
type Image struct {
	// Mark is the text that stands in its place in the body of an article.
	Mark string `json:"-"`
	Name string `json:"name"`
	Type string `json:"type"`
	Data []byte `json:"data"`
}

// Job is something to fill in.
type Job struct {
	Platform Platform
	Form     Form
	Title    string
	Summary  string
	HTML     string // of an article
	Text     string // of a note, and of an article for want of HTML
	Images   []Image
	Cover    *Image // of an article
}

// Result is what became of it.
type Result struct {
	Missing []string // names of the pictures that were not taken
	Notes   []string // what the person should look at
}

// The time things may take. Tests shorten them.
var (
	pageLimit   = 40 * time.Second // until the form is there
	personLimit = 4 * time.Second  // of asking to sign in, as it may pass
	textLimit   = 8 * time.Second
	imageLimit  = 25 * time.Second // each
	uploadLimit = 90 * time.Second // all of them
)

// Fill opens the platform's editor and puts the job in. The tab stays open,
// whether it worked or not.
func (b *Browser) Fill(ctx context.Context, job Job) (*Result, error) {
	select {
	case b.busy <- struct{}{}:
		defer func() { <-b.busy }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	c, err := b.connect(ctx)
	if err != nil {
		return nil, err
	}
	defer c.close()

	f := &filling{Job: job, page: job.Platform.pages[job.Form], res: &Result{}}
	b.mu.Lock()
	reuse := b.waiting[job.Platform.ID]
	delete(b.waiting, job.Platform.ID)
	b.mu.Unlock()
	if f.tab, err = c.open(ctx, f.page.url, reuse); err != nil {
		return nil, err
	}
	if err := f.untilReady(ctx); err != nil {
		var a *Attention
		if errors.As(err, &a) {
			b.mu.Lock()
			b.waiting[job.Platform.ID] = f.tab.target
			b.mu.Unlock()
		}
		return nil, err
	}
	if slices.ContainsFunc(job.Images, func(i Image) bool { return i.Type == "image/gif" }) {
		f.say("动图只带了第一帧")
	}
	if job.Form == Note {
		err = f.note(ctx)
	} else {
		err = f.article(ctx)
	}
	if err != nil {
		var s *scriptError
		if errors.As(err, &s) {
			return nil, fmt.Errorf("没能把文章填进%s：%w", job.Platform.Name, err)
		}
		return nil, err
	}
	return f.res, nil
}

type filling struct {
	Job
	page page
	tab  *tab
	res  *Result
}

func (f *filling) say(format string, args ...any) {
	f.res.Notes = append(f.res.Notes, fmt.Sprintf(format, args...))
}

// untilReady waits for the form, or for the person being asked for.
func (f *filling) untilReady(ctx context.Context) error {
	look := map[string]any{"enter": f.page.enter, "login": f.Platform.login}
	if f.Form == Note {
		look["images"] = true
	} else {
		look["ready"] = f.page.title
	}
	var since time.Time // the person was first asked for
	for end := time.Now().Add(pageLimit); time.Now().Before(end); {
		var state string
		err := f.tab.run(ctx, &state, "look", look)
		if errors.Is(err, errGone) || ctx.Err() != nil {
			return err
		}
		switch {
		case err != nil: // the page is still changing
		case state == "ready":
			return nil
		case state == "":
			since = time.Time{}
		case since.IsZero():
			since = time.Now()
		case time.Since(since) < personLimit:
		case state == "login":
			return &Attention{fmt.Sprintf("还没有登录%s。请在刚打开的浏览器窗口里登录，然后再点一次。登录一次后会记住", f.Platform.Name)}
		default:
			return &Attention{fmt.Sprintf("%s要求验证身份。请在刚打开的浏览器窗口里完成验证，然后再点一次", f.Platform.Name)}
		}
		if err := sleep(ctx, 300*time.Millisecond); err != nil {
			return err
		}
	}
	return fmt.Errorf("%s的编辑器没有出现。可能是网络慢，也可能是页面改版了", f.Platform.Name)
}

func (f *filling) changed(what string) error {
	return fmt.Errorf("在%s里找不到%s，页面可能改版了", f.Platform.Name, what)
}

func (f *filling) article(ctx context.Context) error {
	if ok, err := f.tab.wait(ctx, textLimit, "shown", f.page.body); err != nil {
		return err
	} else if !ok {
		return f.changed("正文编辑器")
	}
	if err := f.empty(ctx); err != nil {
		return err
	}
	if err := f.title(ctx); err != nil {
		return err
	}
	if f.Summary != "" && f.page.summary != "" {
		if limit := f.Platform.Forms[f.Form].Summary; utf8.RuneCountInString(f.Summary) > limit {
			f.say("摘要超过 %d 个字，没有填", limit)
		} else {
			var ok bool
			if err := f.tab.run(ctx, &ok, "setValue", f.page.summary, f.Summary); err != nil {
				return err
			}
			if !ok {
				f.say("摘要没有填上，要手动填")
			}
		}
	}
	if err := f.text(ctx); err != nil {
		return err
	}
	if err := f.images(ctx); err != nil {
		return err
	}
	if f.page.cover == "" {
		return nil
	}
	if f.Cover != nil {
		ok, err := f.cover(ctx)
		if err != nil || ok {
			return err
		}
	}
	f.say("封面没有传上，要手动添加")
	return nil
}

func (f *filling) note(ctx context.Context) error {
	kept, err := f.keep(ctx, f.Images...)
	if err != nil {
		return err
	}
	if len(kept) == 0 {
		return errors.New("图片都用不了，图文至少要有一张 JPG、PNG 或 WebP 图片")
	}
	var taken int
	if err := f.tab.run(ctx, &taken, "chooseImages"); err != nil {
		return err
	}
	for _, i := range kept[min(taken, len(kept)):] {
		f.res.Missing = append(f.res.Missing, i.Name)
	}
	// The form comes once the pictures are on their way.
	if ok, err := f.tab.wait(ctx, uploadLimit, "shown", f.page.title); err != nil {
		return err
	} else if !ok {
		return f.changed("标题输入框")
	}
	if ok, err := f.tab.wait(ctx, textLimit, "shown", f.page.body); err != nil {
		return err
	} else if !ok {
		return f.changed("正文编辑器")
	}
	if err := f.empty(ctx); err != nil {
		return err
	}
	if err := f.title(ctx); err != nil {
		return err
	}
	if err := f.text(ctx); err != nil {
		return err
	}
	ok, err := f.tab.wait(ctx, uploadLimit, "counted", f.page.pictures, taken)
	if err == nil && !ok {
		f.say("没能确认图片都传完了，发布前数一下是不是 %d 张", taken)
	}
	return err
}

// empty makes sure that nothing is written over: platforms bring back what
// was left unpublished.
func (f *filling) empty(ctx context.Context) error {
	var n int
	if err := f.tab.run(ctx, &n, "written", f.page.body); err != nil {
		return err
	}
	if n > 0 {
		return &Attention{fmt.Sprintf("%s的编辑器里已经有没发布的内容。请先在浏览器窗口里发布、保存或清空它，然后再点一次", f.Platform.Name)}
	}
	return nil
}

func (f *filling) title(ctx context.Context) error {
	var ok bool
	if err := f.tab.run(ctx, &ok, "setValue", f.page.title, f.Title); err != nil {
		return err
	}
	if !ok {
		f.say("标题没有完整填上，请检查")
	}
	return nil
}

// text puts the body in by pasting, which is how the editors take formatted
// text, or else as if typed.
func (f *filling) text(ctx context.Context) error {
	if f.Text == "" {
		return nil
	}
	if err := f.tab.run(ctx, nil, "pasteText", f.page.body, f.HTML, f.Text); err != nil {
		return err
	}
	var want int
	if err := f.tab.run(ctx, &want, "(t => squash(t).length)", f.Text); err != nil {
		return err
	}
	// Bullets and the like are not text in the editor.
	most := want * 9 / 10
	ok, err := f.tab.wait(ctx, textLimit, "holds", f.page.body, most)
	if err != nil || ok {
		return err
	}
	var got int
	if err := f.tab.run(ctx, &got, "written", f.page.body); err != nil {
		return err
	}
	if got == 0 {
		if err := f.tab.run(ctx, nil, "toEnd", f.page.body); err != nil {
			return err
		}
		if err := f.tab.call(ctx, "Input.insertText", map[string]any{"text": f.Text}, nil); err != nil {
			return err
		}
		if ok, err = f.tab.wait(ctx, textLimit, "holds", f.page.body, most); err != nil || ok {
			return err
		}
		if err := f.tab.run(ctx, &got, "written", f.page.body); err != nil {
			return err
		}
	}
	if got == 0 {
		return fmt.Errorf("%s的编辑器没有接受正文", f.Platform.Name)
	}
	f.say("正文可能没有填全，请对照原文检查")
	return nil
}

// images puts the pictures of an article where their marks are.
func (f *filling) images(ctx context.Context) error {
	refused, left := false, false
	sent := 0
	for _, i := range f.Images {
		var there bool
		if err := f.tab.run(ctx, &there, "selectMark", f.page.body, i.Mark); err != nil {
			return err
		}
		if !there { // the text around it was not taken
			f.res.Missing = append(f.res.Missing, i.Name)
			continue
		}
		// The editor notices the selection a moment later. The key goes
		// through the browser, so that it is handled as if pressed.
		if err := sleep(ctx, 120*time.Millisecond); err != nil {
			return err
		}
		for _, kind := range []string{"keyDown", "keyUp"} {
			if err := f.tab.call(ctx, "Input.dispatchKeyEvent", map[string]any{
				"type": kind, "key": "Backspace", "code": "Backspace", "windowsVirtualKeyCode": 8,
			}, nil); err != nil {
				return err
			}
		}
		if err := sleep(ctx, 120*time.Millisecond); err != nil {
			return err
		}
		if err := f.tab.run(ctx, &there, "selectMark", f.page.body, i.Mark); err != nil {
			return err
		}
		if there {
			left = true
			f.res.Missing = append(f.res.Missing, i.Name)
			continue
		}
		// After one that did not come, it could still turn up and be taken
		// for the next.
		ok := false
		if !refused {
			var before int
			if err := f.tab.run(ctx, &before, "inEditor", f.page.body); err != nil {
				return err
			}
			if err := f.tab.run(ctx, &ok, "pasteImage", f.page.body, i, f.page.minImage); err != nil {
				return err
			}
			if ok {
				var err error
				if ok, err = f.tab.wait(ctx, imageLimit, "hasImages", f.page.body, before+1); err != nil {
					return err
				}
				refused = !ok
			}
		}
		if ok {
			sent++
		} else {
			f.res.Missing = append(f.res.Missing, i.Name)
		}
	}
	if left {
		f.say("正文里留有「cowrite-image」开头的占位文字，发布前要删掉")
	}
	if sent > 0 {
		if ok, err := f.tab.wait(ctx, uploadLimit, "uploaded", f.page.body); err != nil {
			return err
		} else if !ok {
			f.say("图片可能还在上传，等它传完再发布")
		}
	}
	return nil
}

// keep gives pictures to the page, and returns those it can use.
func (f *filling) keep(ctx context.Context, images ...Image) ([]Image, error) {
	var kept []Image
	for _, i := range images {
		var ok bool
		if err := f.tab.run(ctx, &ok, "keep", i, f.page.minImage); err != nil {
			return nil, err
		}
		if ok {
			kept = append(kept, i)
		} else {
			f.res.Missing = append(f.res.Missing, i.Name)
		}
	}
	return kept, nil
}

// cover adds the cover of an article. The button makes a file input only
// when clicked, so the file dialog it opens is answered instead.
func (f *filling) cover(ctx context.Context) (bool, error) {
	before := len(f.res.Missing)
	kept, err := f.keep(ctx, *f.Cover)
	f.res.Missing = f.res.Missing[:before] // it is spoken of as the cover
	if err != nil || len(kept) == 0 {
		return false, err
	}
	opened := f.tab.c.listen(f.tab.session, "Page.fileChooserOpened")
	if err := f.tab.call(ctx, "Page.setInterceptFileChooserDialog", map[string]any{"enabled": true}, nil); err != nil {
		return false, err
	}
	defer func() {
		_ = f.tab.call(context.WithoutCancel(ctx), "Page.setInterceptFileChooserDialog", map[string]any{"enabled": false}, nil)
	}()
	if ok, err := f.tab.wait(ctx, textLimit, "click", f.page.cover); err != nil || !ok {
		return false, err
	}
	var chooser struct{ BackendNodeID int }
	select {
	case raw := <-opened:
		if err := json.Unmarshal(raw, &chooser); err != nil {
			return false, err
		}
	case <-time.After(textLimit):
		return false, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
	var node struct{ Object struct{ ObjectID string } }
	if err := f.tab.call(ctx, "DOM.resolveNode", map[string]any{"backendNodeId": chooser.BackendNodeID}, &node); err != nil {
		return false, err
	}
	var e evaluated
	if err := f.tab.call(ctx, "Runtime.callFunctionOn", map[string]any{
		"objectId":            node.Object.ObjectID,
		"functionDeclaration": "function() {" + pageScript + "\nreturn choose(this)}",
		"returnByValue":       true, "userGesture": true,
	}, &e); err != nil {
		return false, err
	}
	if err := e.read(nil); err != nil {
		return false, err
	}
	// Then it is cropped, where the suggested crop will do.
	const done = "完成"
	if ok, err := f.tab.wait(ctx, imageLimit, "(t => Boolean(saying(t)))", done); err != nil || !ok {
		return false, err
	}
	if err := sleep(ctx, cropDelay); err != nil {
		return false, err
	}
	if ok, err := f.tab.wait(ctx, textLimit, "click", done); err != nil || !ok {
		return false, err
	}
	return f.tab.wait(ctx, imageLimit, "gone", done)
}

// cropDelay lets the cover be drawn in the dialog before it is cropped.
var cropDelay = 1500 * time.Millisecond
