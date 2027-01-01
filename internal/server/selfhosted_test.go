package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/corollad/cowrite/internal/voice"
)

func TestServerURL(t *testing.T) {
	for typed, want := range map[string]string{
		" http://10.0.0.5:8000 ":                       "http://10.0.0.5:8000/v1",
		"https://ai.example.com/":                      "https://ai.example.com/v1",
		"https://ai.example.com/v1/":                   "https://ai.example.com/v1",
		"https://ai.example.com/v1/chat/completions":   "https://ai.example.com/v1",
		"https://a.example.com/x/audio/transcriptions": "https://a.example.com/x",
		"http://[::1]:9000/v1/models":                  "http://[::1]:9000/v1",
		"":                                             "",
		"10.0.0.5:8000":                                "",
		"ai.example.com/v1":                            "",
		"file:///etc/passwd":                           "",
		"https://me:pw@ai.example.com/v1":              "",
		"https://ai.example.com/v1?key=1":              "",
	} {
		if got, err := serverURL(typed); got != want || (err == nil) != (want != "") {
			t.Errorf("%q: %q, %v; want %q", typed, got, err, want)
		}
	}
}

func TestSilenceIsReadable(t *testing.T) {
	if s, err := voice.DecodeWAVToMono16k(silence()); err != nil || len(s) != 16000 {
		t.Errorf("%d samples, %v", len(s), err)
	}
}

// fakeServer answers like a model server and notes what it was sent.
func fakeServer(t *testing.T, got *[]string) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		model := r.FormValue("model")
		*got = append(*got, strings.Join(strings.Fields(r.URL.Path+" "+r.Header.Get("Authorization")+" "+model), " "))
		switch {
		case strings.HasSuffix(r.URL.Path, "/models"):
			io.WriteString(w, `{"data":[{"id":"qwen"}]}`)
		case strings.HasSuffix(r.URL.Path, "/audio/transcriptions"):
			io.WriteString(w, `{"text":"听到了"}`)
		default:
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"好\"}}]}\n\ndata: [DONE]\n\n")
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestOwnServer(t *testing.T) {
	e := newTestEnv(t)
	var one, two []string
	a, b := fakeServer(t, &one), fakeServer(t, &two)
	type m = map[string]string
	do := func(method, path string, body m, code int, want string) {
		t.Helper()
		rec := e.do(method, path, body, nil)
		if rec.Code != code || !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("%s %s: %d %.300s; want %d %s", method, path, rec.Code, rec.Body, code, want)
		}
	}
	last := func(got []string, want string) {
		t.Helper()
		if len(got) == 0 || got[len(got)-1] != want {
			t.Errorf("sent %q, want %q", got, want)
		}
	}

	do("PUT", "/api/ai/config", m{"providerId": "selfhosted", "model": "qwen"}, 400, "先填服务器地址")
	do("PUT", "/api/ai/config", m{"providerId": "selfhosted", "model": "qwen", "baseURL": a, "apiKey": "chat-key"}, 200, `"hasKey":true`)
	do("PUT", "/api/voice/config", m{"providerId": "selfhosted", "model": "whisper", "baseURL": a + "/v1/", "apiKey": "voice-key"}, 200, `"hasKey":true`)

	// Each with its own key, at the same address.
	do("POST", "/api/ai/test", m{"providerId": "selfhosted", "model": "qwen", "baseURL": a}, 200, "ok")
	last(one, "/v1/chat/completions Bearer chat-key")
	do("POST", "/api/voice/test", m{"providerId": "selfhosted", "model": "whisper", "baseURL": a}, 200, "ok")
	last(one, "/v1/audio/transcriptions Bearer voice-key whisper")

	// A stored key never goes to another server, tested or saved.
	do("POST", "/api/ai/models", m{"providerId": "selfhosted", "baseURL": b}, 200, "qwen")
	last(two, "/v1/models")
	do("POST", "/api/voice/test", m{"providerId": "selfhosted", "model": "w", "baseURL": b}, 200, "ok")
	last(two, "/v1/audio/transcriptions w")
	do("PUT", "/api/ai/config", m{"providerId": "selfhosted", "model": "qwen", "baseURL": b}, 200, `"hasKey":false`)
	do("POST", "/api/ai/test", m{"providerId": "selfhosted", "model": "qwen", "baseURL": b}, 200, "ok")
	if strings.Contains(strings.Join(two, "\n"), "-key") {
		t.Errorf("a key went to the other server: %q", two)
	}

	// Both are remembered while another provider is in use.
	do("PUT", "/api/ai/config", m{"providerId": "ollama", "model": "qwen3"}, 200, "11434")
	do("PUT", "/api/voice/config", m{"providerId": "local"}, 200, "local")
	do("GET", "/api/ai/saved?provider=selfhosted", nil, 200, b+"/v1")
	do("GET", "/api/ai/saved?provider=selfhosted&use=voice", nil, 200, a+"/v1")
	do("GET", "/api/ai/saved?provider=selfhosted&use=voice", nil, 200, `"hasKey":true,"model":"whisper"`)
}
