package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// conn speaks the Chrome DevTools Protocol, as much of it as is needed.
type conn struct {
	ws   *websocket.Conn
	stop context.CancelFunc

	mu      sync.Mutex
	last    int
	pending map[int]pendingCall
	events  map[string]chan json.RawMessage // by session and method
	closed  bool
}

type pendingCall struct {
	session string
	answer  chan message // closed if none will come
}

type message struct {
	ID        int             `json:"id,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
	Method    string          `json:"method,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

var errGone = errors.New("浏览器窗口被关掉了")

func dial(ctx context.Context, address string) (*conn, error) {
	dialCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(dialCtx, address, nil)
	if err != nil {
		return nil, err
	}
	ws.SetReadLimit(-1)
	readCtx, stop := context.WithCancel(context.Background())
	c := &conn{ws: ws, stop: stop, pending: map[int]pendingCall{}, events: map[string]chan json.RawMessage{}}
	go c.read(readCtx)
	return c, nil
}

// close leaves the browser and its tabs as they are.
func (c *conn) close() {
	c.stop()
	_ = c.ws.CloseNow()
}

func (c *conn) read(ctx context.Context) {
	for {
		var m message
		if err := wsjson.Read(ctx, c.ws, &m); err != nil {
			break
		}
		c.mu.Lock()
		if p, ok := c.pending[m.ID]; ok {
			delete(c.pending, m.ID)
			p.answer <- m
		} else if m.Method == "Target.detachedFromTarget" {
			var p struct{ SessionID string }
			_ = json.Unmarshal(m.Params, &p)
			c.dropLocked(func(session string) bool { return session == p.SessionID })
		} else if ch, ok := c.events[m.SessionID+m.Method]; ok {
			select {
			case ch <- m.Params:
			default: // one is waiting already
			}
		}
		c.mu.Unlock()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	c.dropLocked(func(string) bool { return true })
}

// dropLocked gives up on calls that will not be answered, as their tab or
// the browser is gone.
func (c *conn) dropLocked(gone func(session string) bool) {
	for id, p := range c.pending {
		if gone(p.session) {
			delete(c.pending, id)
			close(p.answer)
		}
	}
}

// call runs a method, in a tab if session is set, and reads what it returns
// into out unless that is nil.
func (c *conn) call(ctx context.Context, session, method string, params, out any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return errGone
	}
	c.last++
	id, answer := c.last, make(chan message, 1)
	c.pending[id] = pendingCall{session, answer}
	c.mu.Unlock()

	// Written under its own time limit: a write cut short closes the
	// connection, and the caller may only have given up waiting.
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	if err := wsjson.Write(writeCtx, c.ws, message{ID: id, SessionID: session, Method: method, Params: raw}); err != nil {
		return errGone
	}
	select {
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return ctx.Err()
	case m, ok := <-answer:
		if !ok {
			return errGone
		}
		if m.Error != nil {
			return fmt.Errorf("%s: %s", method, m.Error.Message)
		}
		if out == nil {
			return nil
		}
		return json.Unmarshal(m.Result, out)
	}
}

// listen returns a channel that gets the next event of a kind in a tab.
func (c *conn) listen(session, method string) <-chan json.RawMessage {
	ch := make(chan json.RawMessage, 1)
	c.mu.Lock()
	c.events[session+method] = ch
	c.mu.Unlock()
	return ch
}

// tab is a page being worked on.
type tab struct {
	c       *conn
	target  string
	session string
}

type target struct {
	TargetID string `json:"targetId"`
	Type     string `json:"type"`
	URL      string `json:"url"`
}

// open shows url in a tab: the one called reuse if it is still there, else
// the empty one a new browser starts with, else a new one.
func (c *conn) open(ctx context.Context, url, reuse string) (*tab, error) {
	var all struct{ TargetInfos []target }
	if err := c.call(ctx, "", "Target.getTargets", struct{}{}, &all); err != nil {
		return nil, err
	}
	t := &tab{c: c}
	for _, i := range all.TargetInfos {
		if i.Type != "page" {
			continue
		}
		if i.TargetID == reuse {
			t.target = reuse
			break
		}
		if i.URL == "about:blank" {
			t.target = i.TargetID
		}
	}
	if t.target == "" {
		var made target
		if err := c.call(ctx, "", "Target.createTarget", map[string]any{"url": "about:blank"}, &made); err != nil {
			return nil, err
		}
		t.target = made.TargetID
	}
	var attached struct{ SessionID string }
	if err := c.call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": t.target, "flatten": true}, &attached); err != nil {
		return nil, err
	}
	t.session = attached.SessionID
	// Editors look at whether they have the focus, which a tab in a window
	// behind others does not.
	for method, params := range map[string]any{
		"Page.enable":                        struct{}{},
		"Page.bringToFront":                  struct{}{},
		"Emulation.setFocusEmulationEnabled": map[string]any{"enabled": true},
	} {
		if err := t.call(ctx, method, params, nil); err != nil {
			return nil, err
		}
	}
	var went struct{ ErrorText string }
	if err := t.call(ctx, "Page.navigate", map[string]any{"url": url}, &went); err != nil {
		return nil, err
	}
	if went.ErrorText != "" {
		return nil, fmt.Errorf("网页打不开，请检查网络：%s", went.ErrorText)
	}
	return t, nil
}

func (t *tab) call(ctx context.Context, method string, params, out any) error {
	return t.c.call(ctx, t.session, method, params, out)
}

// scriptError is what a script in the page threw.
type scriptError struct{ msg string }

func (e *scriptError) Error() string { return e.msg }

type evaluated struct {
	Result struct {
		Value json.RawMessage `json:"value"`
	} `json:"result"`
	ExceptionDetails *struct {
		Text      string `json:"text"`
		Exception struct {
			Description string `json:"description"`
		} `json:"exception"`
	} `json:"exceptionDetails"`
}

func (e *evaluated) read(out any) error {
	if x := e.ExceptionDetails; x != nil {
		return &scriptError{x.Text + " " + x.Exception.Description}
	}
	if out == nil || len(e.Result.Value) == 0 {
		return nil
	}
	return json.Unmarshal(e.Result.Value, out)
}

// run calls a function from page.js in the page, as if in answer to a click.
func (t *tab) run(ctx context.Context, out any, name string, args ...any) error {
	raw, err := json.Marshal(append([]any{}, args...))
	if err != nil {
		return err
	}
	var e evaluated
	if err := t.call(ctx, "Runtime.evaluate", map[string]any{
		"expression":   "(() => {" + pageScript + "\nreturn " + name + "(..." + string(raw) + ")})()",
		"awaitPromise": true, "returnByValue": true, "userGesture": true,
	}, &e); err != nil {
		return err
	}
	return e.read(out)
}

// wait runs a function until it returns true. Errors are taken to come from
// the page being replaced by the next one, as when it loads.
func (t *tab) wait(ctx context.Context, limit time.Duration, name string, args ...any) (bool, error) {
	for end := time.Now().Add(limit); ; {
		var ok bool
		err := t.run(ctx, &ok, name, args...)
		if errors.Is(err, errGone) || ctx.Err() != nil {
			return false, err
		}
		if err == nil && ok {
			return true, nil
		}
		if time.Now().After(end) {
			return false, nil
		}
		if err := sleep(ctx, 250*time.Millisecond); err != nil {
			return false, err
		}
	}
}
