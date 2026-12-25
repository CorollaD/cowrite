package ai

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/shared"
)

// Delta is one piece of a streamed response.
type Delta struct {
	Text string
	// Reset means the text so far led up to a tool call ("let me look that
	// up") and is not part of the answer, which starts over after it.
	Reset bool
	Done  bool
	Err   error
}

// Request is a single-turn completion.
type Request struct {
	System      string
	Prompt      string
	Model       string
	Temperature float64
	// NoThinking asks a reasoning model to answer directly. Rewriting
	// tasks need no deliberation, and on Doubao Seed the thinking pass
	// costs 15-25 seconds for a sentence that takes two to produce.
	NoThinking bool

	// Tools the model may call. CallTool runs one and returns what the
	// model is told; failures are told to it as text too.
	Tools    []Tool
	CallTool func(ctx context.Context, name, args string) string
}

// Tool describes a function the model may call.
type Tool struct {
	Name        string
	Description string
	Parameters  map[string]any // JSON schema
}

// maxToolRounds bounds how often the model may call tools before it has to
// answer with what it has.
const maxToolRounds = 8

// Client talks to one OpenAI-compatible endpoint.
//
// Every provider cowrite supports speaks this protocol, so a provider is a
// base URL and a key rather than a separate implementation.
type Client struct {
	api openai.Client
}

// httpClient is shared by all providers.
//
// It deliberately sets no overall timeout: http.Client.Timeout covers the
// whole exchange including reading the body, which would cut off a long
// generation mid-stream. Only the wait for response headers is bounded.
var httpClient = &http.Client{
	Transport: &http.Transport{
		ResponseHeaderTimeout: 60 * time.Second,
		IdleConnTimeout:       90 * time.Second,
	},
}

func NewClient(baseURL, apiKey string) *Client {
	opts := []option.RequestOption{
		option.WithBaseURL(baseURL),
		option.WithHTTPClient(httpClient),
	}
	// Local servers accept any key, but the SDK requires one to be set.
	if apiKey == "" {
		apiKey = "not-needed"
	}
	opts = append(opts, option.WithAPIKey(apiKey))
	return &Client{api: openai.NewClient(opts...)}
}

// Stream runs a completion, emitting deltas as they arrive.
//
// The returned channel is closed when the stream ends. Cancelling ctx stops
// the upstream request, so a user who closes the page or hits stop does not
// keep paying for tokens.
func (c *Client) Stream(ctx context.Context, req Request) (<-chan Delta, error) {
	if req.Model == "" {
		return nil, fmt.Errorf("no model selected")
	}

	messages := []openai.ChatCompletionMessageParamUnion{}
	if req.System != "" {
		messages = append(messages, openai.SystemMessage(req.System))
	}
	messages = append(messages, openai.UserMessage(req.Prompt))

	params := openai.ChatCompletionNewParams{
		Model:    req.Model,
		Messages: messages,
	}
	if req.Temperature > 0 {
		params.Temperature = openai.Float(req.Temperature)
	}

	// Not part of the OpenAI schema, so it goes in as a raw field.
	// Providers that do not understand it ignore it.
	var opts []option.RequestOption
	if req.NoThinking {
		opts = append(opts,
			option.WithJSONSet("thinking", map[string]string{"type": "disabled"}))
	}

	for _, t := range req.Tools {
		params.Tools = append(params.Tools, openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
			Name:        t.Name,
			Description: openai.String(t.Description),
			Parameters:  t.Parameters,
		}))
	}

	out := make(chan Delta)
	go func() {
		defer close(out)
		send := func(d Delta) bool {
			select {
			case out <- d:
				return true
			case <-ctx.Done():
				return false
			}
		}

		for round := 0; ; round++ {
			if len(req.Tools) > 0 && round == maxToolRounds {
				params.ToolChoice = openai.ChatCompletionToolChoiceOptionUnionParam{
					OfAuto: openai.String("none"),
				}
			}
			text, calls, err := c.streamOnce(ctx, params, opts, send)
			if ctx.Err() != nil {
				return // the user's doing, not a failure
			}
			if err != nil {
				send(Delta{Err: err})
				return
			}
			if len(calls) == 0 || req.CallTool == nil || round >= maxToolRounds {
				send(Delta{Done: true})
				return
			}

			if text != "" && !send(Delta{Reset: true}) {
				return
			}
			said := openai.ChatCompletionAssistantMessageParam{}
			if text != "" {
				said.Content.OfString = openai.String(text)
			}
			for _, call := range calls {
				said.ToolCalls = append(said.ToolCalls, openai.ChatCompletionMessageToolCallUnionParam{
					OfFunction: &openai.ChatCompletionMessageFunctionToolCallParam{
						ID: call.id,
						Function: openai.ChatCompletionMessageFunctionToolCallFunctionParam{
							Name: call.name, Arguments: call.args,
						},
					},
				})
			}
			params.Messages = append(params.Messages,
				openai.ChatCompletionMessageParamUnion{OfAssistant: &said})
			for _, call := range calls {
				result := req.CallTool(ctx, call.name, call.args)
				if ctx.Err() != nil {
					return
				}
				params.Messages = append(params.Messages, openai.ToolMessage(result, call.id))
			}
		}
	}()
	return out, nil
}

type toolCall struct{ id, name, args string }

// streamOnce runs one model response, passing its text to send, and returns
// the whole text and any tool calls it asked for.
func (c *Client) streamOnce(ctx context.Context, params openai.ChatCompletionNewParams, opts []option.RequestOption, send func(Delta) bool) (string, []toolCall, error) {
	stream := c.api.Chat.Completions.NewStreaming(ctx, params, opts...)
	defer stream.Close()

	var text strings.Builder
	calls := map[int64]*toolCall{}
	for stream.Next() {
		chunk := stream.Current()
		if len(chunk.Choices) == 0 {
			continue
		}
		delta := chunk.Choices[0].Delta
		// A call arrives in pieces: its id and name first, then its
		// arguments a few characters at a time.
		for _, part := range delta.ToolCalls {
			call := calls[part.Index]
			if call == nil {
				call = &toolCall{}
				calls[part.Index] = call
			}
			if part.ID != "" {
				call.id = part.ID
			}
			if part.Function.Name != "" {
				call.name = part.Function.Name
			}
			call.args += part.Function.Arguments
		}
		if delta.Content != "" {
			text.WriteString(delta.Content)
			if !send(Delta{Text: delta.Content}) {
				return "", nil, ctx.Err()
			}
		}
	}
	if err := stream.Err(); err != nil {
		return "", nil, err
	}

	var ordered []toolCall
	for _, i := range slices.Sorted(maps.Keys(calls)) {
		call := *calls[i]
		if call.id == "" { // some local servers leave it out
			call.id = fmt.Sprintf("call_%d", i)
		}
		if strings.TrimSpace(call.args) == "" {
			call.args = "{}"
		}
		ordered = append(ordered, call)
	}
	return text.String(), ordered, nil
}
