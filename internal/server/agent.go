package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/corollad/cowrite/internal/ai"
	"github.com/corollad/cowrite/internal/voice"
	"github.com/go-chi/chi/v5"
)

// Operating the app by voice. The model decides what to do and the page
// does it: the tools are described and carried out by assets/agent.js, and
// this only passes calls and their results between the two.

const (
	// A spoken instruction can take many small steps.
	agentRounds = 24
	// Far more than the page has; a request beyond it is not from there.
	maxAgentTools = 64
	// What one call may tell the model, in bytes.
	maxAgentResult = 64 << 10
)

type agentRequest struct {
	Text    string            `json:"text"`
	State   string            `json:"state"`
	History []voice.AgentTurn `json:"history"`
	Tools   []struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		Parameters  map[string]any `json:"parameters"`
	} `json:"tools"`
}

// handleVoiceAgent prepares a job that carries out a spoken instruction.
// It is streamed like any other, with a "call" event for each thing the
// page is to do.
func (s *Server) handleVoiceAgent(w http.ResponseWriter, r *http.Request) {
	var req agentRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Text) == "" ||
		len(req.Tools) == 0 || len(req.Tools) > maxAgentTools {
		s.fail(w, http.StatusBadRequest, "invalid request body", err)
		return
	}
	cfg, err := s.currentConfig()
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "read ai config", err)
		return
	}
	if cfg.BaseURL == "" || cfg.Model == "" {
		s.fail(w, http.StatusBadRequest, "AI 尚未配置，请先在设置里选择模型", nil)
		return
	}
	key, err := s.secrets.Get(chatSecret(cfg.ProviderID, cfg.BaseURL))
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "read api key", err)
		return
	}

	job := &aiJob{
		client: ai.NewClient(cfg.BaseURL, key),
		page:   true,
		req: ai.Request{
			System:      voice.AgentSystem,
			Prompt:      voice.BuildAgentPrompt(req.Text, req.State, req.History, time.Now()),
			Model:       cfg.Model,
			Temperature: 0.2,
			// The person is waiting for something to happen.
			NoThinking: true,
			MaxRounds:  agentRounds,
		},
	}
	for _, t := range req.Tools {
		job.req.Tools = append(job.req.Tools, ai.Tool{Name: t.Name, Description: t.Description, Parameters: t.Parameters})
	}
	id := s.newJobID()
	s.jobs.add(id, job)
	writeJSON(w, http.StatusAccepted, map[string]string{"jobId": id})
}

// callPage has the page carry out the model's calls. It waits as long as
// the page is there, since a call may be a question for the person.
func (s *Server) callPage(req *ai.Request, notify func(toolEvent) bool) {
	req.CallTool = func(ctx context.Context, name, args string) string {
		if strings.TrimSpace(args) == "" {
			args = "{}"
		}
		if !json.Valid([]byte(args)) {
			return "错误：参数不是有效的 JSON"
		}
		id, answer, done := s.calls.open()
		defer done()
		if !notify(toolEvent{"call", map[string]any{"id": id, "name": name, "args": json.RawMessage(args)}}) {
			return ""
		}
		select {
		case result := <-answer:
			return result
		case <-ctx.Done():
			return ""
		}
	}
}

// handleAgentResult takes what came of a call.
func (s *Server) handleAgentResult(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Result string `json:"result"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2*maxAgentResult)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.fail(w, http.StatusBadRequest, "invalid request body", err)
		return
	}
	if len(req.Result) > maxAgentResult {
		req.Result = strings.ToValidUTF8(req.Result[:maxAgentResult], "") + "\n……（结果太长，后面省略）"
	}
	if !s.calls.answer(chi.URLParam(r, "id"), req.Result) {
		s.fail(w, http.StatusNotFound, "这次调用已经结束", nil)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
