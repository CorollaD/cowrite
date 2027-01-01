package server

import (
	"bufio"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

const agentBody = `{"text":"找春天","state":"没有打开文章","tools":[{"name":"find_articles","description":"d","parameters":{"type":"object"}}]}`

// TestVoiceAgent has the page carry out a call and the model hear of it.
func TestVoiceAgent(t *testing.T) {
	_, app, model, ran := toolEnv(t)
	post := func(path, body string) *http.Response {
		t.Helper()
		res, err := http.Post(app.URL+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		return res
	}
	var job struct{ JobID string }
	if err := json.NewDecoder(post("/api/voice/agent", agentBody).Body).Decode(&job); err != nil || job.JobID == "" {
		t.Fatalf("no job: %v", err)
	}
	res, err := http.Get(app.URL + "/api/ai/stream/" + job.JobID)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()

	var event, text string
	calls := 0
	for lines := bufio.NewScanner(res.Body); lines.Scan(); {
		line := lines.Text()
		if name, ok := strings.CutPrefix(line, "event: "); ok {
			event = name
		}
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}
		switch event {
		case "call":
			calls++
			var call struct {
				ID, Name string
				Args     struct{ Q string }
			}
			if err := json.Unmarshal([]byte(data), &call); err != nil || call.Name != "find_articles" || call.Args.Q != "春" {
				t.Fatalf("call %s: %v", data, err)
			}
			if got := post("/api/voice/agent/result/"+call.ID, `{"result":"a1「春天」"}`).StatusCode; got != http.StatusNoContent {
				t.Fatalf("result: %d", got)
			}
			if got := post("/api/voice/agent/result/"+call.ID, `{"result":"又来"}`).StatusCode; got == http.StatusNoContent {
				t.Error("a call was answered twice")
			}
		case "reset":
			text = ""
		case "delta":
			var s string
			_ = json.Unmarshal([]byte(data), &s)
			text += s
		case "error":
			t.Fatal(data)
		}
	}
	if calls != 1 || text != "a1「春天」" {
		t.Errorf("calls %d, text %q", calls, text)
	}
	if *ran != 0 {
		t.Error("a tool of the user's MCP servers ran")
	}
	model.mu.Lock()
	defer model.mu.Unlock()
	if sent, _ := json.Marshal(model.seen[0]); !strings.Contains(string(sent), "用户说：找春天") || strings.Contains(string(sent), "look") {
		t.Errorf("request: %s", sent)
	}
}

func TestVoiceAgentNeedsAModelAndTools(t *testing.T) {
	e := newTestEnv(t)
	send := func(body string) int {
		var v map[string]any
		if err := json.Unmarshal([]byte(body), &v); err != nil {
			t.Fatal(err)
		}
		return e.do("POST", "/api/voice/agent", v, nil).Code
	}
	for _, body := range []string{agentBody, `{"text":"","tools":[]}`, `{"text":"你好","tools":[]}`} {
		if got := send(body); got != http.StatusBadRequest {
			t.Errorf("%s: %d", body, got)
		}
	}
}
