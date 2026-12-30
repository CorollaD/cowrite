// Package browser fills articles into platform editors by driving a Chrome
// or Edge already installed on this computer, with no extension to install.
//
// The browser runs with a profile of cowrite's own, so it shares nothing
// with the user's everyday one: they sign in to a platform there once, and
// it stays signed in. cowrite only fills the editor. The person looks it
// over and presses publish, and deals with whatever the platform asks of
// them, such as signing in or a captcha.
package browser

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// ErrNoBrowser is returned when there is no browser to drive.
var ErrNoBrowser = errors.New("没有找到 Chrome 或 Edge，请先安装其中一个")

// Attention is an error that the person has to clear in the browser window
// before trying again. Nothing was filled in yet.
type Attention struct{ msg string }

func (e *Attention) Error() string { return e.msg }

// Browser is the browser cowrite publishes with.
type Browser struct {
	dir  string // its profile
	args []string

	busy chan struct{} // held by the one job that is running

	mu      sync.Mutex
	waiting map[string]string // by platform: the tab left open to sign in
}

// New returns a browser whose profile is kept in dir. Nothing is started
// until there is something to fill in.
func New(dir string) *Browser {
	return &Browser{dir: dir, busy: make(chan struct{}, 1), waiting: map[string]string{}}
}

// Name is the browser that would be used, or empty if there is none.
func Name() string {
	name, _ := find()
	return name
}

type candidate struct{ name, path string }

func find() (name, path string) {
	if p := os.Getenv("COWRITE_BROWSER"); p != "" {
		return strings.TrimSuffix(filepath.Base(p), ".exe"), p
	}
	for _, c := range candidates() {
		if filepath.IsAbs(c.path) {
			if info, err := os.Stat(c.path); err == nil && !info.IsDir() {
				return c.name, c.path
			}
		} else if p, err := exec.LookPath(c.path); err == nil {
			return c.name, p
		}
	}
	return "", ""
}

func candidates() []candidate {
	const chrome, edge, brave, chromium = "Google Chrome", "Microsoft Edge", "Brave", "Chromium"
	var out []candidate
	switch runtime.GOOS {
	case "darwin":
		home, _ := os.UserHomeDir()
		for _, c := range []candidate{{chrome, chrome}, {edge, edge}, {brave, "Brave Browser"}, {chromium, chromium}} {
			app := filepath.Join("Applications", c.path+".app", "Contents", "MacOS", c.path)
			out = append(out, candidate{c.name, "/" + app}, candidate{c.name, filepath.Join(home, app)})
		}
	case "windows":
		for _, c := range []candidate{
			{chrome, `Google\Chrome\Application\chrome.exe`},
			{edge, `Microsoft\Edge\Application\msedge.exe`},
			{brave, `BraveSoftware\Brave-Browser\Application\brave.exe`},
		} {
			for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "LocalAppData"} {
				if root := os.Getenv(env); root != "" {
					out = append(out, candidate{c.name, filepath.Join(root, c.path)})
				}
			}
		}
	default:
		out = []candidate{
			{chrome, "google-chrome"}, {chrome, "google-chrome-stable"},
			{edge, "microsoft-edge"}, {edge, "microsoft-edge-stable"},
			{brave, "brave-browser"}, {chromium, "chromium"}, {chromium, "chromium-browser"},
		}
	}
	return out
}

// portFile is where the browser writes the port and address it can be
// driven at. The address holds a random id, so other programs that come to
// use the port are not taken for the browser.
const portFile = "DevToolsActivePort"

const startTimeout = 30 * time.Second

// connect returns a connection to the browser, starting it if need be. It
// is left running afterwards: the person still has to publish from it.
func (b *Browser) connect(ctx context.Context) (*conn, error) {
	if c, err := b.attach(ctx); err == nil {
		return c, nil
	}
	_, path := find()
	if path == "" {
		return nil, ErrNoBrowser
	}
	// It holds sign-ins, so it is nobody else's to read.
	if err := os.MkdirAll(b.dir, 0o700); err != nil {
		return nil, fmt.Errorf("打不开浏览器: %w", err)
	}
	_ = os.Remove(filepath.Join(b.dir, portFile)) // of a run that is over

	cmd := exec.Command(path, append([]string{
		"--user-data-dir=" + b.dir,
		// Any free port, on the loopback interface. Web pages cannot use
		// it: the browser refuses connections that come with an Origin.
		"--remote-debugging-port=0",
		"--no-first-run", "--no-default-browser-check",
	}, append(b.args, "about:blank")...)...)
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("打不开浏览器: %w", err)
	}
	go func() { _ = cmd.Wait() }()

	deadline := time.Now().Add(startTimeout)
	for time.Now().Before(deadline) {
		if c, err := b.attach(ctx); err == nil {
			return c, nil
		}
		if err := sleep(ctx, 150*time.Millisecond); err != nil {
			return nil, err
		}
	}
	return nil, errors.New("浏览器没有响应。请退出 cowrite 打开的那个浏览器，再试一次")
}

// attach connects to the browser if it is running.
func (b *Browser) attach(ctx context.Context) (*conn, error) {
	data, err := os.ReadFile(filepath.Join(b.dir, portFile))
	if err != nil {
		return nil, err
	}
	port, path, ok := strings.Cut(strings.TrimSpace(string(data)), "\n")
	if !ok {
		return nil, errors.New("incomplete " + portFile)
	}
	return dial(ctx, "ws://"+net.JoinHostPort("127.0.0.1", strings.TrimSpace(port))+strings.TrimSpace(path))
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
