package server

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/corollad/cowrite/internal/ai"
	"github.com/corollad/cowrite/internal/voice"
)

// ownServer names what is stored about a model on the person's own server.
// The one for writing and the one for transcription are often two programs
// with an address and a key each, unlike the services in the catalog.
type ownServer struct {
	url, model string // settings
	key        string // start of the secrets' names
}

var (
	ownChat = ownServer{
		url:   settingBaseURL + "." + ai.SelfHosted,
		model: settingModelFor(ai.SelfHosted),
		key:   ai.SelfHosted,
	}
	ownVoice = ownServer{
		url:   settingVoiceBaseURL + "." + ai.SelfHosted,
		model: settingVoiceModel + "." + ai.SelfHosted,
		key:   ai.SelfHosted + "-voice",
	}
)

// serverURL tidies the address of an OpenAI-compatible server as typed,
// which may be that of the server alone or of one of its functions.
func serverURL(typed string) (string, error) {
	typed = strings.TrimSpace(typed)
	if typed == "" {
		return "", errors.New("先填服务器地址")
	}
	u, err := url.Parse(typed)
	if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
		return "", errors.New("服务器地址要以 http:// 或 https:// 开头，例如 https://ai.example.com/v1")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("服务器地址里不要带账号、密码或参数，Key 填在下面")
	}
	path := strings.TrimRight(u.Path, "/")
	for _, end := range []string{"/chat/completions", "/audio/transcriptions", "/models"} {
		path = strings.TrimSuffix(path, end)
	}
	if path == "" {
		path = "/v1"
	}
	return u.Scheme + "://" + u.Host + path, nil
}

// secret names the stored key for a server. It goes by the address, so that a
// key can never be sent to another server than the one it was entered for,
// whatever is filled in later or in another workspace.
func (o ownServer) secret(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return o.key
	}
	return o.key + " " + u.Scheme + "://" + strings.ToLower(u.Host)
}

// chatSecret names the stored key of the writing model.
func chatSecret(providerID, address string) string {
	if providerID == ai.SelfHosted {
		return ownChat.secret(address)
	}
	return providerID
}

// saveOwn remembers an address and a model while another provider is in use.
func (s *Server) saveOwn(o ownServer, address, model string) error {
	if err := s.db.SetSetting(o.url, address); err != nil {
		return err
	}
	return s.db.SetSetting(o.model, model)
}

// handleTestVoice has the person's own server transcribe a second of
// silence, with settings that need not be saved.
func (s *Server) handleTestVoice(w http.ResponseWriter, r *http.Request) {
	var req saveVoiceConfigRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.fail(w, http.StatusBadRequest, "invalid request body", err)
		return
	}
	address, err := serverURL(req.BaseURL)
	if err != nil {
		s.fail(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	key := strings.TrimSpace(req.APIKey)
	if key == "" {
		if key, err = s.secrets.Get(ownVoice.secret(address)); err != nil {
			s.fail(w, http.StatusInternalServerError, "read api key", err)
			return
		}
	}
	tr := &voice.Transcriber{BaseURL: address, APIKey: key, Model: strings.TrimSpace(req.Model)}
	if _, err := tr.Transcribe(r.Context(), silence(), "test.wav", strings.TrimSpace(req.Language), ""); err != nil {
		s.fail(w, http.StatusBadGateway, err.Error(), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// silence is a second of it, as 16 kHz mono WAV.
func silence() []byte {
	const rate, size = 16000, 2 * 16000
	b := append(make([]byte, 0, 44+size), "RIFF"...)
	b = binary.LittleEndian.AppendUint32(b, 36+size)
	b = append(b, "WAVEfmt "...)
	b = binary.LittleEndian.AppendUint32(b, 16)
	b = binary.LittleEndian.AppendUint16(b, 1) // PCM
	b = binary.LittleEndian.AppendUint16(b, 1) // channels
	b = binary.LittleEndian.AppendUint32(b, rate)
	b = binary.LittleEndian.AppendUint32(b, 2*rate)
	b = binary.LittleEndian.AppendUint16(b, 2)
	b = binary.LittleEndian.AppendUint16(b, 16) // bits
	b = append(b, "data"...)
	b = binary.LittleEndian.AppendUint32(b, size)
	return append(b, make([]byte, size)...)
}
