package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The settings page checks what is filled in, not what was saved before.
func TestCheckingSettingsBeforeSaving(t *testing.T) {
	e := newTestEnv(t)
	var auth, sent string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		if strings.HasSuffix(r.URL.Path, "/models") {
			io.WriteString(w, `{"data":[{"id":"models/a"},{"id":"b"}]}`)
			return
		}
		b, _ := io.ReadAll(r.Body)
		sent = string(b)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"好\"}}]}\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(api.Close)

	body := map[string]string{"providerId": "mine", "baseURL": api.URL, "model": " old ", "apiKey": " saved-key\n"}
	if rec := e.do("PUT", "/api/ai/config", body, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"model":"old"`) {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	rec := e.do("POST", "/api/ai/test", map[string]string{"providerId": "mine", "model": "new", "apiKey": "typed"}, nil)
	if rec.Code != http.StatusOK || auth != "Bearer typed" || !strings.Contains(sent, `"new"`) {
		t.Errorf("test: %d %s, sent %s with %q", rec.Code, rec.Body, sent, auth)
	}
	rec = e.do("POST", "/api/ai/models", map[string]string{"providerId": "mine"}, nil)
	if got := strings.TrimSpace(rec.Body.String()); got != `["a","b"]` || auth != "Bearer saved-key" {
		t.Errorf("models: %d %s with %q", rec.Code, got, auth)
	}

	// A request cannot have a stored key sent to an address of its choice.
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("the address in the request was used")
	}))
	t.Cleanup(other.Close)
	e.do("POST", "/api/ai/models", map[string]string{"providerId": "mine", "baseURL": other.URL}, nil)

	for _, bad := range []map[string]string{
		{}, {"providerId": "unknown"}, {"providerId": "zhipu", "model": "x"}, {"providerId": "mine"},
	} {
		if rec := e.do("POST", "/api/ai/test", bad, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("test %v: %d %s", bad, rec.Code, rec.Body)
		}
	}
	if rec := e.do("PUT", "/api/ai/config", map[string]string{"providerId": "zhipu"}, nil); rec.Code != http.StatusBadRequest {
		t.Errorf("saved without a model: %d", rec.Code)
	}
}

func TestSettingsRememberEachProvider(t *testing.T) {
	e := newTestEnv(t)
	for _, c := range []map[string]string{
		{"providerId": "zhipu", "model": "glm-5.4", "apiKey": "k"},
		{"providerId": "deepseek", "model": "deepseek-chat"},
	} {
		if rec := e.do("PUT", "/api/ai/config", c, nil); rec.Code != http.StatusOK {
			t.Fatalf("save: %d %s", rec.Code, rec.Body)
		}
	}
	if got := e.do("GET", "/api/ai/saved?provider=zhipu", nil, nil).Body.String(); !strings.Contains(got, `"hasKey":true`) || !strings.Contains(got, `"glm-5.4"`) {
		t.Errorf("zhipu: %s", got)
	}
	// Retired by the provider since it was saved.
	if got := e.do("GET", "/api/ai/config", nil, nil).Body.String(); !strings.Contains(got, `"model":"deepseek-flash"`) {
		t.Errorf("config: %s", got)
	}

	// Earlier versions filled in a chat model for transcription.
	e.do("PUT", "/api/voice/config", map[string]string{"providerId": "groq", "model": "llama-3.3-70b-versatile"}, nil)
	if got := e.do("GET", "/api/voice/config", nil, nil).Body.String(); !strings.Contains(got, `"model":"whisper-large-v3-turbo"`) {
		t.Errorf("voice: %.300s", got)
	}
}
