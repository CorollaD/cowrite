package server

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/corollad/cowrite/internal/voice"
)

func TestLocalVoiceConfigAndStatus(t *testing.T) {
	env := newTestEnv(t)
	h := env.h

	modelDir := t.TempDir()

	// Save local offline provider config.
	body, _ := json.Marshal(saveVoiceConfigRequest{
		ProviderID:    providerLocal,
		Language:      "auto",
		LocalModelDir: modelDir,
	})
	req := httptest.NewRequest(http.MethodPut, "/api/voice/config", bytes.NewReader(body))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/voice/config = %d: %s", rec.Code, rec.Body.String())
	}

	var cfg voiceConfig
	if err := json.Unmarshal(rec.Body.Bytes(), &cfg); err != nil {
		t.Fatalf("decode config: %v", err)
	}
	if cfg.ProviderID != providerLocal || cfg.LocalModelDir != modelDir {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if cfg.LocalStatus.Ready {
		t.Fatalf("empty model dir should not be ready: %+v", cfg.LocalStatus)
	}

	// Populate stub model files and check /api/voice/local/status.
	for _, name := range []string{voice.SenseVoiceModelFile, voice.SenseVoiceTokensFile, voice.SileroVADFile} {
		if err := os.WriteFile(filepath.Join(modelDir, name), []byte("stub"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	req = httptest.NewRequest(http.MethodGet, "/api/voice/local/status", nil)
	req.Host = "127.0.0.1:8080"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/voice/local/status = %d: %s", rec.Code, rec.Body.String())
	}
	var stResp struct {
		Status voice.ModelStatus `json:"status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &stResp); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if !stResp.Status.HasModel || !stResp.Status.HasTokens || !stResp.Status.HasVAD {
		t.Errorf("expected all local model files detected: %+v", stResp.Status)
	}
	if stResp.Status.Ready != voice.LocalASRSupported {
		t.Errorf("Ready = %v, want %v", stResp.Status.Ready, voice.LocalASRSupported)
	}
}

func TestLocalVoiceTranscribeReportsMissingModel(t *testing.T) {
	env := newTestEnv(t)
	h := env.h

	emptyDir := t.TempDir()
	body, _ := json.Marshal(saveVoiceConfigRequest{
		ProviderID:    providerLocal,
		LocalModelDir: emptyDir,
	})
	req := httptest.NewRequest(http.MethodPut, "/api/voice/config", bytes.NewReader(body))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("save config: %d %s", rec.Code, rec.Body.String())
	}

	var mp bytes.Buffer
	mw := multipart.NewWriter(&mp)
	fw, err := mw.CreateFormFile("audio", "clip.wav")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write([]byte("RIFF\x24\x00\x00\x00WAVE"))
	_ = mw.Close()

	req = httptest.NewRequest(http.MethodPost, "/api/voice/transcribe", &mp)
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("POST /api/voice/transcribe = %d, want 502: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "model.int8.onnx") && voice.LocalASRSupported {
		t.Errorf("expected missing model hint, got: %s", rec.Body.String())
	}
}
