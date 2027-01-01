package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestCatalogIsConsistent(t *testing.T) {
	seen := map[string]bool{}
	for _, p := range Catalog {
		if seen[p.ID] {
			t.Errorf("%s is listed twice", p.ID)
		}
		seen[p.ID] = true
		if p.Notes == "" || p.ID != SelfHosted && !strings.HasPrefix(p.KeyURL, "https://") {
			t.Errorf("%s lacks notes or a link: %+v", p.ID, p)
		}
		if p.Chat && p.Auth == AuthAPIKey && len(p.Models) == 0 {
			t.Errorf("%s offers no chat model", p.ID)
		}
		if p.Voice && p.Custom == "" && len(p.VoiceModels) == 0 {
			t.Errorf("%s offers no transcription model", p.ID)
		}
		for old, now := range p.Retired {
			if !slices.Contains(p.Models, now) || slices.Contains(p.Models, old) {
				t.Errorf("%s: %s is replaced by %s, offered are %v", p.ID, old, now, p.Models)
			}
		}
		for _, m := range p.VoiceModels {
			if p.CurrentVoiceModel(m) != m {
				t.Errorf("%s: %s is not kept", p.ID, m)
			}
		}
	}
}

func TestSavedModelsAreBroughtUpToDate(t *testing.T) {
	deepseek, _ := FindProvider("deepseek")
	groq, _ := FindProvider("groq")
	for _, c := range []struct{ got, want string }{
		{deepseek.CurrentModel("deepseek-chat"), "deepseek-flash"},
		{deepseek.CurrentModel("deepseek-v4-pro"), "deepseek-v4-pro"},
		{deepseek.CurrentModel("typed-by-hand"), "typed-by-hand"},
		{groq.CurrentVoiceModel("llama-3.3-70b-versatile"), "whisper-large-v3-turbo"},
		{groq.CurrentVoiceModel("openai/gpt-oss-120b"), "whisper-large-v3-turbo"},
		{groq.CurrentVoiceModel("typed-by-hand"), "typed-by-hand"},
	} {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
}

// A model that refuses a parameter is asked again without it, and from then
// on without it straight away.
func TestStreamDropsWhatTheModelRefuses(t *testing.T) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		_, temperature := req["temperature"]
		_, thinking := req["thinking"]
		effort, _ := req["reasoning_effort"].(string)
		switch {
		case thinking:
			asked = append(asked, "thinking")
		case effort != "":
			asked = append(asked, effort)
		default:
			asked = append(asked, "bare")
		}
		if temperature || thinking {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":{"message":"not supported"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"好\"}}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "k")
	c.quiet = QuietThinkingOff
	for _, want := range [][]string{{"thinking", "thinking", "low"}, {"low"}} {
		asked = nil
		deltas, err := c.Stream(context.Background(), Request{Model: "m", Prompt: "x", Temperature: 0.3, NoThinking: true})
		if err != nil {
			t.Fatal(err)
		}
		text := ""
		for d := range deltas {
			if d.Err != nil {
				t.Fatal(d.Err)
			}
			text += d.Text
		}
		if text != "好" || !slices.Equal(asked, want) {
			t.Errorf("text %q after asking %v, want %v", text, asked, want)
		}
	}
}

func TestFailuresSayWhatToDo(t *testing.T) {
	code, body := 0, ""
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		w.WriteHeader(code)
		io.WriteString(w, body)
	}))
	defer srv.Close()
	for _, c := range []struct {
		code       int
		body, want string
	}{
		{401, `{"error":{"message":"bad key"}}`, "API Key 不对，或者没有填（401）：bad key"},
		{402, `{"error":{"message":"Insufficient Balance"}}`, "账户余额不足（402）：Insufficient Balance"},
		{404, `{"message":"no such model"}`, "找不到这个模型，换一个再试（404）：no such model"},
		{400, `[{"error":{"message":"API key not valid"}}]`, "API Key 不对，或者没有填（400）：API key not valid"},
	} {
		code, body, asked = c.code, c.body, 0
		deltas, err := NewClient(srv.URL, "k").Stream(context.Background(), Request{Model: "m", Prompt: "x"})
		if err != nil {
			t.Fatal(err)
		}
		d := <-deltas
		if d.Err == nil || !strings.Contains(d.Err.Error(), c.want) {
			t.Errorf("%d: %v", c.code, d.Err)
		}
		if c.code != 400 && asked != 1 {
			t.Errorf("%d: asked %d times", c.code, asked)
		}
	}

	code, body = 401, `{"message":"Token is invalid."}`
	if _, err := ListModels(context.Background(), srv.URL, "k"); err == nil || !strings.Contains(err.Error(), "Token is invalid.") {
		t.Errorf("models: %v", err)
	}
}

// Servers such as vLLM turn thinking off in the chat template. One that does
// not know the field still gets the temperature.
func TestUnknownServersAreAskedNotToThink(t *testing.T) {
	var asked []string
	strict := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		asked = append(asked, string(b))
		if strict && strings.Contains(string(b), "chat_template_kwargs") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	for _, strict = range []bool{false, true} {
		asked = nil
		deltas, err := NewClient(srv.URL, "").Stream(context.Background(),
			Request{Model: fmt.Sprint("m", strict), Prompt: "x", Temperature: 0.3, NoThinking: true})
		if err != nil {
			t.Fatal(err)
		}
		for d := range deltas {
			if d.Err != nil {
				t.Fatal(d.Err)
			}
		}
		last := asked[len(asked)-1]
		if !strings.Contains(asked[0], `"chat_template_kwargs":{"enable_thinking":false}`) ||
			!strings.Contains(last, `"temperature":0.3`) || strict != (len(asked) == 2) {
			t.Errorf("strict %v: asked %v", strict, asked)
		}
	}
}
