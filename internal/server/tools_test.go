package server

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// fakeModel stands in for a provider: it asks for a tool, then answers with
// what the tool said.
type fakeModel struct {
	mu   sync.Mutex
	seen []map[string]any
}

func (f *fakeModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req map[string]any
	_ = json.NewDecoder(r.Body).Decode(&req)
	f.mu.Lock()
	f.seen = append(f.seen, req)
	f.mu.Unlock()

	w.Header().Set("Content-Type", "text/event-stream")
	chunk := func(delta string) {
		fmt.Fprintf(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":%s}]}\n\n", delta)
	}
	messages := req["messages"].([]any)
	last := messages[len(messages)-1].(map[string]any)
	if last["role"] == "tool" {
		text, _ := json.Marshal(last["content"])
		chunk(`{"content":` + string(text) + `}`)
	} else if tools, _ := req["tools"].([]any); len(tools) > 0 {
		name := tools[0].(map[string]any)["function"].(map[string]any)["name"].(string)
		chunk(`{"content":"我查一下"}`)
		chunk(`{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"` + name + `","arguments":"{\"q\":"}}]}`)
		chunk(`{"tool_calls":[{"index":0,"function":{"arguments":"\"春\"}"}}]}`)
	} else {
		chunk(`{"content":"没有工具"}`)
	}
	io.WriteString(w, "data: [DONE]\n\n")
}

// toolEnv runs the real HTTP server against a fake model and an MCP server
// with one tool, and counts how often that tool ran.
func toolEnv(t *testing.T) (*testEnv, *httptest.Server, *fakeModel, *int) {
	e := newTestEnv(t)
	model := &fakeModel{}
	api := httptest.NewServer(model)
	t.Cleanup(api.Close)
	for k, v := range map[string]string{settingProviderID: "x", settingBaseURL: api.URL, settingModel: "m"} {
		if err := e.srv.db.SetSetting(k, v); err != nil {
			t.Fatal(err)
		}
	}

	ran := new(int)
	srv := mcp.NewServer(&mcp.Implementation{Name: "资料"}, nil)
	type in struct {
		Q string `json:"q"`
	}
	mcp.AddTool(srv, &mcp.Tool{Name: "look.up"}, func(_ context.Context, _ *mcp.CallToolRequest, a in) (*mcp.CallToolResult, any, error) {
		*ran++
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "关于" + a.Q}}}, nil, nil
	})
	tools := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil))
	t.Cleanup(tools.Close)
	t.Cleanup(e.srv.tools.Close)
	rec := e.do("PUT", "/api/mcp", map[string]string{"config": `{"mcpServers":{"资料":{"url":"` + tools.URL + `"}}}`}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("save mcp: %d %s", rec.Code, rec.Body)
	}

	app := httptest.NewServer(e.h)
	t.Cleanup(app.Close)
	return e, app, model, ran
}

func TestDraftingASkill(t *testing.T) {
	e := newTestEnv(t)
	var sent string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		sent = string(b)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"好\"}}]}\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(api.Close)
	for k, v := range map[string]string{settingProviderID: "x", settingBaseURL: api.URL, settingModel: "m"} {
		if err := e.srv.db.SetSetting(k, v); err != nil {
			t.Fatal(err)
		}
	}
	mine := map[string]string{"content": "---\nname: 我的\ndescription: d\n---\n\n只写短句。\n"}
	if rec := e.do("PUT", "/api/skills", mine, nil); rec.Code != http.StatusOK {
		t.Fatalf("save skill: %d %s", rec.Code, rec.Body)
	}

	var job struct{ JobID string }
	rec := e.do("POST", "/api/ai/run", map[string]string{"command": "skill", "text": "写给家长"}, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &job); err != nil || job.JobID == "" {
		t.Fatalf("run: %d %s", rec.Code, rec.Body)
	}
	e.do("GET", "/api/ai/stream/"+job.JobID, nil, nil)
	if !strings.Contains(sent, "写给家长") || !strings.Contains(sent, "祈使句") {
		t.Errorf("the request lacks the description or the guide: %s", sent)
	}
	if strings.Contains(sent, "只写短句") {
		t.Error("the person's own skills were applied to the draft")
	}
}

// runAI runs a command, answering any approval with decision, and returns
// the final text and the names of the events seen.
func runAI(t *testing.T, app *httptest.Server, decision string) (string, []string) {
	t.Helper()
	post := func(path, body string) *http.Response {
		res, err := http.Post(app.URL+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		return res
	}
	var job struct{ JobID string }
	if err := json.NewDecoder(post("/api/ai/run", `{"command":"polish","text":"春天"}`).Body).Decode(&job); err != nil {
		t.Fatal(err)
	}
	res, err := http.Get(app.URL + "/api/ai/stream/" + job.JobID)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()

	text, event := "", ""
	var events []string
	lines := bufio.NewScanner(res.Body)
	for lines.Scan() {
		if v, ok := strings.CutPrefix(lines.Text(), "event: "); ok {
			event = v
			events = append(events, v)
			if v == "reset" {
				text = ""
			}
		}
		data, ok := strings.CutPrefix(lines.Text(), "data: ")
		if !ok {
			continue
		}
		switch event {
		case "delta":
			var s string
			_ = json.Unmarshal([]byte(data), &s)
			text += s
		case "error":
			t.Fatalf("stream error: %s", data)
		case "approve":
			var a struct {
				ID, Server, Tool string
				Args             map[string]any
			}
			if err := json.Unmarshal([]byte(data), &a); err != nil || a.Tool != "look.up" || a.Args["q"] != "春" {
				t.Fatalf("approve event %s: %v", data, err)
			}
			if r := post("/api/ai/approve/"+a.ID, `{"decision":"`+decision+`"}`); r.StatusCode != http.StatusNoContent {
				t.Fatalf("approve: %d", r.StatusCode)
			}
		}
	}
	return text, events
}

func TestAIToolCallNeedsApproval(t *testing.T) {
	_, app, _, ran := toolEnv(t)

	if text, _ := runAI(t, app, "deny"); *ran != 0 || !strings.Contains(text, "没有允许") {
		t.Errorf("denied call: ran %d times, text %q", *ran, text)
	}
	text, events := runAI(t, app, "once")
	if *ran != 1 || text != "关于春" {
		t.Errorf("allowed call: ran %d times, text %q, events %v", *ran, text, events)
	}
	runAI(t, app, "always")
	if _, events := runAI(t, app, "deny"); *ran != 3 || strings.Contains(strings.Join(events, " "), "approve") {
		t.Errorf("after always: ran %d times, events %v", *ran, events)
	}
}

func TestAIUsesEnabledSkills(t *testing.T) {
	e, app, model, _ := toolEnv(t)
	e.do("PUT", "/api/mcp", map[string]string{"config": ""}, nil)
	system := func() string {
		runAI(t, app, "")
		model.mu.Lock()
		defer model.mu.Unlock()
		last := model.seen[len(model.seen)-1]
		return last["messages"].([]any)[0].(map[string]any)["content"].(string)
	}

	sk := "---\nname: 简洁\ndescription: d\n---\n\n少用形容词\n"
	if rec := e.do("PUT", "/api/skills", map[string]string{"content": sk}, nil); rec.Code != http.StatusOK {
		t.Fatalf("save skill: %d %s", rec.Code, rec.Body)
	}
	if s := system(); !strings.Contains(s, "少用形容词") {
		t.Errorf("enabled skill missing from %q", s)
	}
	renamed := strings.Replace(sk, "简洁", "简短", 1)
	e.do("PUT", "/api/skills", map[string]string{"content": renamed, "replaces": "简洁"}, nil)
	if s := system(); !strings.Contains(s, "## 简短") || strings.Contains(s, "## 简洁") {
		t.Errorf("after rename: %q", s)
	}
	e.do("PUT", "/api/skills/enabled", map[string]any{"name": "简短", "enabled": false}, nil)
	if s := system(); strings.Contains(s, "少用形容词") {
		t.Errorf("disabled skill still in %q", s)
	}
}
