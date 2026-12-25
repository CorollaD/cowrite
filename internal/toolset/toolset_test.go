package toolset

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Started with this set, the test binary is an MCP server itself.
const actAsServer = "COWRITE_TEST_MCP_SERVER"

func TestMain(m *testing.M) {
	switch os.Getenv(actAsServer) {
	case "":
		os.Exit(m.Run())
	case "broken":
		fmt.Fprintln(os.Stderr, "missing token")
		os.Exit(1)
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: "test"}, nil)
	mcp.AddTool(srv, &mcp.Tool{Name: "env"}, func(_ context.Context, _ *mcp.CallToolRequest, in struct {
		Name string `json:"name"`
	}) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: os.Getenv(in.Name)}}}, nil, nil
	})
	mcp.AddTool(srv, &mcp.Tool{Name: "crash"}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
		os.Exit(1)
		return nil, nil, nil
	})
	_ = srv.Run(context.Background(), &mcp.StdioTransport{})
	os.Exit(0)
}

func manager(t *testing.T, cfg string) *Manager {
	t.Helper()
	m := New(filepath.Join(t.TempDir(), "mcp.json"))
	t.Cleanup(m.Close)
	exe, _ := json.Marshal(os.Args[0])
	if err := m.SetJSON(strings.ReplaceAll(cfg, "SELF", string(exe))); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestRunsCommandServers(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "private")
	m := manager(t, `{"mcpServers":{
		"good": {"command": SELF, "env": {"COWRITE_TEST_MCP_SERVER": "1", "TOKEN": "abc"}},
		"bad":  {"command": SELF, "env": {"COWRITE_TEST_MCP_SERVER": "broken"}},
		"off":  {"command": "nonexistent", "disabled": true}}}`)
	ctx := context.Background()
	st, err := m.Connect(ctx)
	if err != nil || len(st) != 2 {
		t.Fatalf("connect = %+v, %v", st, err)
	}
	if st[0].Server != "bad" || !strings.Contains(st[0].Error, "missing token") {
		t.Errorf("a server that fails to start should say why: %+v", st[0])
	}
	if st[1].Error != "" || len(st[1].Tools) != 2 {
		t.Fatalf("good server = %+v", st[1])
	}
	tools := map[string]Tool{}
	for _, tool := range st[1].Tools {
		tools[tool.Name] = tool
	}
	get := func(name string) string {
		out, err := m.Call(ctx, tools["env"], json.RawMessage(`{"name":"`+name+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := get("TOKEN"); got != "abc" {
		t.Errorf("configured env = %q", got)
	}
	if got := get("DEEPSEEK_API_KEY"); got != "" {
		t.Error("the user's own keys were passed to the server")
	}

	// A server that died is started again the next time it is needed.
	if _, err := m.Call(ctx, tools["crash"], json.RawMessage(`{}`)); err == nil {
		t.Error("crash not reported")
	}
	if st, _ := m.Connect(ctx); st[1].Error != "" {
		t.Errorf("not restarted: %s", st[1].Error)
	}
	if got := get("TOKEN"); got != "abc" {
		t.Errorf("after restart = %q", got)
	}
}

func TestSecretsStayHidden(t *testing.T) {
	m := manager(t, `{"mcpServers":{"a":{"url":"https://example.com","headers":{"Authorization":"s3cret"}}}}`)
	shown, err := m.MaskedJSON()
	if err != nil || strings.Contains(shown, "s3cret") {
		t.Fatalf("shown = %s, %v", shown, err)
	}
	if err := m.SetJSON(shown); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(m.Path())
	if !strings.Contains(string(data), "s3cret") {
		t.Error("saving what was shown lost the secret")
	}
	if info, _ := os.Stat(m.Path()); runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", info.Mode())
	}
	if err := m.SetJSON(strings.Replace(shown, `"a"`, `"b"`, 1)); !errors.Is(err, ErrInvalid) {
		t.Errorf("a placeholder with nothing behind it was accepted: %v", err)
	}
}

func TestRejectsBadConfig(t *testing.T) {
	m := New(filepath.Join(t.TempDir(), "mcp.json"))
	for _, bad := range []string{
		`{`, `{}`, `{"mcpServers":{"a":{}}}`, `{"mcpServers":{"a":{"command":"x","url":"http://y"}}}`,
		`{"mcpServers":{"a":{"url":"file:///etc/passwd"}}}`,
	} {
		if err := m.SetJSON(bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("SetJSON(%s) = %v", bad, err)
		}
	}
}

func TestFunctionNamesAreUniqueAndValid(t *testing.T) {
	used := map[string]bool{}
	for _, name := range []string{"查找", "搜索", strings.Repeat("x", 200), strings.Repeat("x", 201)} {
		id := functionName(Tool{Server: "资料", Name: name}, used)
		if len(id) > 64 || notFunctionName.MatchString(id) {
			t.Errorf("%q -> %q", name, id)
		}
	}
	if len(used) != 4 {
		t.Errorf("collisions: %v", used)
	}
}
