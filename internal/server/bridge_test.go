package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/corollad/cowrite/internal/publish/bridge"
)

// extension connects as the browser extension and answers every job.
func (e *testEnv) extension(answer func(bridge.Request) map[string]any) {
	e.t.Helper()
	srv := httptest.NewServer(e.srv.bridge.Handler())
	e.t.Cleanup(srv.Close)
	ctx := context.Background()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": {"chrome-extension://abc"}},
	})
	if err != nil {
		e.t.Fatal(err)
	}
	c.SetReadLimit(-1)
	e.t.Cleanup(func() { c.CloseNow() })
	if err := wsjson.Write(ctx, c, map[string]string{"type": "hello", "token": e.srv.bridge.Token()}); err != nil {
		e.t.Fatal(err)
	}
	go func() {
		for {
			var msg struct {
				Type    string         `json:"type"`
				Payload bridge.Request `json:"payload"`
			}
			if wsjson.Read(ctx, c, &msg) != nil {
				return
			}
			if msg.Type == "publish" {
				res := answer(msg.Payload)
				res["id"], res["ok"] = msg.Payload.ID, true
				_ = wsjson.Write(ctx, c, map[string]any{"type": "result", "payload": res})
			}
		}
	}()
	for range 100 {
		if e.srv.bridge.Connected() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	e.t.Fatal("the extension did not connect")
}

type sentTo struct {
	Missing  []string `json:"missing"`
	Outdated bool     `json:"outdated"`
}

func TestImagesGoToMarkdownPlatforms(t *testing.T) {
	e := newTestEnv(t)
	body := "![](images/%E5%9B%BE.png) ![](images/b.png) ![](images/b.png) ![](gone.png) ![](https://x/y.png)\n"
	e.write("posts/a/one.md", "# 一\n\n"+body)
	e.write("posts/a/images/图.png", "one")
	e.write("posts/a/images/b.png", "two")
	e.sync()
	id := e.items()["一"].ID

	var got bridge.Request
	failed := any([]string{"images/b.png"})
	e.extension(func(r bridge.Request) map[string]any {
		got = r
		if failed == nil {
			return map[string]any{}
		}
		return map[string]any{"failed": failed}
	})
	send := func(platform string) sentTo {
		t.Helper()
		var out sentTo
		raw := e.must(200, "POST", "/api/posts/"+id+"/publish/extension", map[string]string{"platform": platform})
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	out := send("juejin")
	if !strings.Contains(got.Markdown, body) || !strings.Contains(got.Template,
		"![](cowrite-image-0001) ![](cowrite-image-0002) ![](cowrite-image-0002) ![](gone.png) ![](https://x/y.png)") {
		t.Errorf("sent %q and %q", got.Markdown, got.Template)
	}
	if len(got.Images) != 2 || got.Images[0].Name != "images/图.png" || string(got.Images[0].Data) != "one" ||
		got.Images[0].Src != "images/%E5%9B%BE.png" || got.Images[1].Type != "image/png" {
		t.Errorf("images: %+v", got.Images)
	}
	if want := []string{"gone.png", "images/b.png"}; !slices.Equal(out.Missing, want) || out.Outdated {
		t.Errorf("got %+v, want %v missing", out, want)
	}

	// An extension from before images were uploaded says nothing about them.
	failed = nil
	if out = send("juejin"); len(out.Missing) != 3 || !out.Outdated {
		t.Errorf("old extension: %+v", out)
	}
	if out = send("zhihu"); !slices.Equal(out.Missing, []string{"gone.png"}) || out.Outdated || !strings.Contains(got.HTML, "data:image/png") {
		t.Errorf("zhihu: %+v", out)
	}
	for _, gone := range []string{"csdn", "segmentfault"} {
		if rec := e.do("POST", "/api/posts/"+id+"/publish/extension", map[string]string{"platform": gone}, nil); rec.Code != 400 {
			t.Errorf("%s: %d", gone, rec.Code)
		}
	}
}
