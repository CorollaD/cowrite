// Package toolset connects cowrite's AI commands to MCP servers the user has
// configured, in the same JSON format other MCP clients use.
package toolset

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/corollad/cowrite/internal/workspace"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	connectTimeout = 45 * time.Second // npx may download the server first
	callTimeout    = 2 * time.Minute
	maxResult      = 20000 // characters of a result passed to the model

	// Masked stands in for stored secrets in what the browser is sent. Sent
	// back unchanged, it means "keep the stored value".
	Masked = "••••••"
)

// ServerConfig is one entry of mcpServers.
type ServerConfig struct {
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Cwd     string            `json:"cwd,omitempty"`

	Type    string            `json:"type,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`

	Disabled bool `json:"disabled,omitempty"`
	// AutoApprove names tools that run without asking.
	AutoApprove []string `json:"autoApprove,omitempty"`
}

type Config struct {
	Servers map[string]ServerConfig `json:"mcpServers"`
}

// ErrInvalid marks a problem with the configuration the user wrote.
var ErrInvalid = errors.New("invalid config")

func (c Config) validate() error {
	for name, s := range c.Servers {
		switch {
		case strings.TrimSpace(name) == "":
			return fmt.Errorf("%w: 有一个服务器没有名字", ErrInvalid)
		case s.Command == "" && s.URL == "":
			return fmt.Errorf("%w: %s 缺少 command 或 url", ErrInvalid, name)
		case s.Command != "" && s.URL != "":
			return fmt.Errorf("%w: %s 的 command 和 url 只能填一个", ErrInvalid, name)
		case s.Type == "sse":
			return fmt.Errorf("%w: %s 用的是旧的 sse 方式，只支持 Streamable HTTP 地址", ErrInvalid, name)
		}
		if s.URL != "" {
			if u, err := url.Parse(s.URL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return fmt.Errorf("%w: %s 的 url 不是 http(s) 地址", ErrInvalid, name)
			}
		}
	}
	return nil
}

// Tool is one tool offered by a connected server.
type Tool struct {
	Server      string         `json:"server"`
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Schema      map[string]any `json:"-"`
	// ID is unique across servers and fits what model APIs accept as a
	// function name.
	ID string `json:"-"`
}

// Status says how connecting to one server went.
type Status struct {
	Server string `json:"server"`
	Error  string `json:"error,omitempty"`
	Tools  []Tool `json:"tools"`
}

type conn struct {
	mu      sync.Mutex // held while connecting, so that happens once
	cfg     ServerConfig
	session *mcp.ClientSession
	cancel  context.CancelFunc
}

// Manager holds the configuration and the open connections. Servers are
// started when first needed and kept running until Close or a change.
//
// The configuration lives outside the workspace: it names programs to run,
// and a workspace may be a folder someone else shared.
type Manager struct {
	path string

	mu    sync.Mutex
	conns map[string]*conn
}

func New(path string) *Manager { return &Manager{path: path, conns: map[string]*conn{}} }

func (m *Manager) Path() string { return m.path }

func (m *Manager) load() (Config, error) {
	c := Config{Servers: map[string]ServerConfig{}}
	data, err := os.ReadFile(m.path)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, fmt.Errorf("read mcp config: %w", err)
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return c, fmt.Errorf("%s 不是有效的 JSON：%w", m.path, err)
	}
	return c, c.validate()
}

func (m *Manager) save(c Config) error {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("encode mcp config: %w", err)
	}
	// 0600: env and headers hold access tokens.
	if err := workspace.WriteAtomic(m.path, data, 0o600); err != nil {
		return fmt.Errorf("write mcp config: %w", err)
	}
	return nil
}

// MaskedJSON returns the configuration as JSON, with env and header values
// hidden.
func (m *Manager) MaskedJSON() (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, err := m.load()
	if err != nil {
		return "", err
	}
	for _, s := range c.Servers {
		for _, secrets := range []map[string]string{s.Env, s.Headers} {
			for k := range secrets {
				secrets[k] = Masked
			}
		}
	}
	data, err := json.MarshalIndent(c, "", "  ")
	return string(data), err
}

// SetJSON replaces the configuration, and stops servers whose entry changed.
func (m *Manager) SetJSON(text string) error {
	c := Config{}
	if strings.TrimSpace(text) != "" {
		if err := json.Unmarshal([]byte(text), &c); err != nil {
			return fmt.Errorf("%w: 不是有效的 JSON：%v", ErrInvalid, err)
		}
		if c.Servers == nil {
			return fmt.Errorf("%w: 最外层要有 mcpServers", ErrInvalid)
		}
	}
	if err := c.validate(); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	// If the stored file is broken there is nothing to keep from it.
	old, _ := m.load()
	for name, s := range c.Servers {
		for _, p := range []struct{ now, was map[string]string }{
			{s.Env, old.Servers[name].Env}, {s.Headers, old.Servers[name].Headers},
		} {
			for k, v := range p.now {
				if v != Masked {
					continue
				}
				if _, ok := p.was[k]; !ok {
					return fmt.Errorf("%w: %s 的 %s 没有保存过，请填实际的值", ErrInvalid, name, k)
				}
				p.now[k] = p.was[k]
			}
		}
	}
	if err := m.save(c); err != nil {
		return err
	}
	for name, cn := range m.conns {
		if s, ok := c.Servers[name]; !ok || s.Disabled || !sameServer(s, cn.cfg) {
			delete(m.conns, name)
			go cn.close()
		}
	}
	return nil
}

func sameServer(a, b ServerConfig) bool {
	a.AutoApprove, b.AutoApprove = nil, nil
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// Approved reports whether a tool may run without asking.
func (m *Manager) Approved(t Tool) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, err := m.load()
	return err == nil && slices.Contains(c.Servers[t.Server].AutoApprove, t.Name)
}

// Approve lets a tool run without asking from now on.
func (m *Manager) Approve(t Tool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, err := m.load()
	if err != nil {
		return err
	}
	s, ok := c.Servers[t.Server]
	if !ok || slices.Contains(s.AutoApprove, t.Name) {
		return nil
	}
	s.AutoApprove = append(s.AutoApprove, t.Name)
	c.Servers[t.Server] = s
	return m.save(c)
}

// Active reports whether any server is switched on.
func (m *Manager) Active() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, err := m.load()
	if err != nil {
		return true // so that Connect gets to report it
	}
	for _, s := range c.Servers {
		if !s.Disabled {
			return true
		}
	}
	return false
}

// Connect connects to every enabled server, in parallel, and reports what
// each one offers. One that fails does not hold back the others.
func (m *Manager) Connect(ctx context.Context) ([]Status, error) {
	m.mu.Lock()
	c, err := m.load()
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	var names []string
	var conns []*conn
	for _, name := range slices.Sorted(maps.Keys(c.Servers)) {
		if c.Servers[name].Disabled {
			continue
		}
		cn := m.conns[name]
		if cn != nil && !sameServer(cn.cfg, c.Servers[name]) { // edited by hand
			go cn.close()
			cn = nil
		}
		if cn == nil {
			cn = &conn{cfg: c.Servers[name]}
			m.conns[name] = cn
		}
		names, conns = append(names, name), append(conns, cn)
	}
	m.mu.Unlock()

	out := make([]Status, len(names))
	var wg sync.WaitGroup
	for i, cn := range conns {
		wg.Go(func() {
			out[i] = Status{Server: names[i], Tools: []Tool{}}
			tools, err := cn.tools(ctx)
			if err != nil {
				out[i].Error = err.Error()
				return
			}
			for _, t := range tools {
				schema, _ := t.InputSchema.(map[string]any)
				if schema == nil {
					schema = map[string]any{"type": "object", "properties": map[string]any{}}
				}
				out[i].Tools = append(out[i].Tools, Tool{
					Server: names[i], Name: t.Name, Description: t.Description, Schema: schema,
				})
			}
		})
	}
	wg.Wait()

	used := map[string]bool{}
	for i := range out {
		for j := range out[i].Tools {
			out[i].Tools[j].ID = functionName(out[i].Tools[j], used)
		}
	}
	return out, nil
}

var notFunctionName = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

func functionName(t Tool, used map[string]bool) string {
	base := strings.Trim(notFunctionName.ReplaceAllString(t.Server+"__"+t.Name, "_"), "_")
	if base == "" {
		base = "tool"
	}
	base = base[:min(len(base), 60)]
	id := base
	for i := 2; used[id]; i++ {
		id = fmt.Sprintf("%s_%d", base, i)
	}
	used[id] = true
	return id
}

// Call runs a tool and returns its result as text.
func (m *Manager) Call(ctx context.Context, t Tool, args json.RawMessage) (string, error) {
	m.mu.Lock()
	cn := m.conns[t.Server]
	m.mu.Unlock()
	if cn == nil {
		return "", errors.New("服务器已断开")
	}
	cn.mu.Lock()
	session := cn.session
	cn.mu.Unlock()
	if session == nil {
		return "", errors.New("服务器已断开")
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: t.Name, Arguments: args})
	if err != nil {
		return "", err
	}
	text := resultText(res)
	if res.IsError {
		return "", errors.New(text)
	}
	return text, nil
}

func resultText(res *mcp.CallToolResult) string {
	var parts []string
	for _, c := range res.Content {
		switch c := c.(type) {
		case *mcp.TextContent:
			parts = append(parts, c.Text)
		case *mcp.EmbeddedResource:
			if c.Resource != nil && c.Resource.Text != "" {
				parts = append(parts, c.Resource.Text)
			}
		case *mcp.ResourceLink:
			parts = append(parts, c.Name+" "+c.URI)
		default:
			parts = append(parts, "（有一段图片或音频，无法显示）")
		}
	}
	if len(parts) == 0 && res.StructuredContent != nil {
		data, _ := json.Marshal(res.StructuredContent)
		parts = append(parts, string(data))
	}
	text := strings.Join(parts, "\n")
	if r := []rune(text); len(r) > maxResult {
		text = string(r[:maxResult]) + "\n……（结果太长，后面省略）"
	}
	return text
}

// Close stops every server.
func (m *Manager) Close() {
	m.mu.Lock()
	conns := m.conns
	m.conns = map[string]*conn{}
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, cn := range conns {
		wg.Go(cn.close)
	}
	wg.Wait()
}

func (cn *conn) close() {
	cn.mu.Lock()
	defer cn.mu.Unlock()
	cn.closeLocked()
}

func (cn *conn) closeLocked() {
	if cn.session != nil {
		_ = cn.session.Close()
		cn.cancel()
		cn.session = nil
	}
}

func (cn *conn) tools(ctx context.Context) ([]*mcp.Tool, error) {
	cn.mu.Lock()
	defer cn.mu.Unlock()
	if cn.session != nil {
		if tools, err := listTools(ctx, cn.session); err == nil {
			return tools, nil
		} else if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		cn.closeLocked() // it died since last time; start it again
	}
	if err := cn.connect(ctx); err != nil {
		return nil, err
	}
	return listTools(ctx, cn.session)
}

func listTools(ctx context.Context, s *mcp.ClientSession) ([]*mcp.Tool, error) {
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	var out []*mcp.Tool
	if s.InitializeResult().Capabilities.Tools == nil {
		return out, nil
	}
	for t, err := range s.Tools(ctx, nil) {
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

func (cn *conn) connect(ctx context.Context) error {
	// The session outlives the request that opened it, so it gets its own
	// context, cancelled only if connecting takes too long or is abandoned.
	life, cancel := context.WithCancel(context.Background())
	giveUp := time.AfterFunc(connectTimeout, cancel)
	stillWanted := context.AfterFunc(ctx, cancel)

	var stderr *tail
	var transport mcp.Transport
	if cn.cfg.URL != "" {
		transport = &mcp.StreamableClientTransport{
			Endpoint:             cn.cfg.URL,
			HTTPClient:           &http.Client{Transport: headerTransport(cn.cfg.Headers)},
			DisableStandaloneSSE: true,
		}
	} else {
		cmd, err := command(cn.cfg)
		if err != nil {
			cancel()
			return err
		}
		stderr = &tail{}
		cmd.Stderr = stderr
		transport = &mcp.CommandTransport{Command: cmd, TerminateDuration: 2 * time.Second}
	}

	client := mcp.NewClient(&mcp.Implementation{Name: "cowrite", Version: "1"}, nil)
	session, err := client.Connect(life, transport, nil)
	inTime := giveUp.Stop()
	if !stillWanted() && err == nil {
		err = ctx.Err()
	}
	if err == nil && !inTime {
		err = context.DeadlineExceeded
	}
	if err != nil {
		cancel()
		if session != nil {
			_ = session.Close()
		}
		if !inTime {
			err = fmt.Errorf("%d 秒内没有连上", int(connectTimeout.Seconds()))
		}
		if stderr != nil {
			if s := stderr.String(); s != "" {
				err = fmt.Errorf("%w\n%s", err, s)
			}
		}
		return err
	}
	cn.session, cn.cancel = session, cancel
	return nil
}

type headerTransport map[string]string

func (h headerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	for k, v := range h {
		r.Header.Set(k, v)
	}
	return http.DefaultTransport.RoundTrip(r)
}

// passedEnv are the variables a server is started with, besides those in its
// own configuration. The rest may hold keys that are none of its business.
var passedEnv = []string{
	"HOME", "USER", "LOGNAME", "SHELL", "TERM", "LANG", "LC_ALL", "TMPDIR", "PATH",
	"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy",
	"APPDATA", "LOCALAPPDATA", "USERPROFILE", "USERNAME", "HOMEDRIVE", "HOMEPATH",
	"SYSTEMROOT", "SYSTEMDRIVE", "COMSPEC", "PATHEXT", "TEMP", "TMP", "PROGRAMFILES",
}

func command(cfg ServerConfig) (*exec.Cmd, error) {
	path, err := exec.LookPath(cfg.Command)
	if err != nil {
		// An app opened from the desktop does not get the PATH set up in the
		// user's shell, which is where npx and uvx usually are.
		useShellPath()
		if path, err = exec.LookPath(cfg.Command); err != nil {
			return nil, fmt.Errorf("找不到命令 %s，可以改填完整路径", cfg.Command)
		}
	}
	cmd := exec.Command(path, cfg.Args...)
	cmd.Dir = cfg.Cwd
	for _, k := range passedEnv {
		if v, ok := os.LookupEnv(k); ok {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	for k, v := range cfg.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	hideWindow(cmd)
	return cmd, nil
}

// tail keeps the end of a server's error output, to explain a failed start.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > 800 {
		t.buf = t.buf[len(t.buf)-800:]
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(strings.ToValidUTF8(string(t.buf), ""))
}
