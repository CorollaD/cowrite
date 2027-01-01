package ai

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/packages/param"
	"github.com/openai/openai-go/v3/shared"
)

// Delta is one piece of a streamed response.
type Delta struct {
	Text string
	// Reset means the text so far led up to a tool call ("let me look that
	// up") and is not part of the answer, which starts over after it.
	Reset bool
	// Part is set when work on that part of a long text starts, from 1.
	Part int
	Done bool
	Err  error
}

// Incomplete is the error for an answer that broke off: the request worked,
// but the text so far is not all of it.
type Incomplete string

func (e Incomplete) Error() string { return string(e) }

// brokenOff tells from a finish reason whether the answer is unfinished.
// Reasons that are not known count as finished: providers have their own
// names for that, and some give none.
func brokenOff(reason string) error {
	switch reason {
	case "length", "max_tokens", "model_context_window_exceeded":
		return Incomplete("模型写到长度上限就停了，后面的没有写完。选短一点的文字，或换一个模型再试")
	case "content_filter", "sensitive":
		return Incomplete("服务商的内容审核中断了输出，后面的没有写完")
	case "network_error", "insufficient_system_resource":
		return Incomplete("服务商中途出错，后面的没有写完，过一会儿再试")
	}
	return nil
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

	// Pictures go after the prompt. Not every model takes them.
	Pictures []Picture

	// Tools the model may call. CallTool runs one and returns what the
	// model is told; failures are told to it as text too.
	Tools    []Tool
	CallTool func(ctx context.Context, name, args string) string
	// MaxRounds is how often it may call tools; 0 is for looking things
	// up while writing.
	MaxRounds int
}

// Picture is an image shown to the model, with what it is called.
type Picture struct {
	Label string
	JPEG  []byte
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
	api     openai.Client
	baseURL string
	quiet   Quiet
}

// httpClient is shared by all providers.
//
// It deliberately sets no overall timeout: http.Client.Timeout covers the
// whole exchange including reading the body, which would cut off a long
// generation mid-stream. Only the wait for response headers is bounded.
var httpClient = &http.Client{Transport: transport()}

// transport starts from Go's defaults, which bound connecting and follow the
// proxy settings in the environment.
func transport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = 60 * time.Second
	return t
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
	c := &Client{api: openai.NewClient(opts...), baseURL: baseURL, quiet: QuietTemplate}
	for _, p := range Catalog {
		if p.BaseURL != "" && p.BaseURL == baseURL {
			c.quiet = p.Quiet
		}
	}
	return c
}

// variant is a way to ask: with a temperature or not, and with a field that
// limits thinking.
type variant struct {
	temperature bool
	quiet       Quiet
}

// variants lists the ways to ask, best first. Which parameters a model takes
// differs between models of one provider and changes with new versions: some
// refuse any temperature, some refuse to stop thinking. A refused request
// costs nothing, so the next way is tried.
func (c *Client) variants(req Request) []variant {
	all := []variant{{true, Quiet{}}, {}}
	if req.NoThinking {
		all = []variant{{true, c.quiet}, {false, c.quiet}, {false, QuietEffortLow}, {}}
		if c.quiet.Field == QuietTemplate.Field {
			// Whether the server knows it is a guess, which is no reason to
			// go without a temperature.
			all = slices.Insert(all, 1, variant{true, Quiet{}})
		}
	}
	var out []variant
	for _, v := range all {
		if !slices.ContainsFunc(out, func(o variant) bool {
			return o.temperature == v.temperature && o.quiet.Field == v.quiet.Field &&
				fmt.Sprint(o.quiet.Value) == fmt.Sprint(v.quiet.Value)
		}) {
			out = append(out, v)
		}
	}
	return out
}

// accepted remembers which variant a model took, by address and model, so
// that only the first request is refused.
var accepted sync.Map

// refused reports whether the provider objected to the request itself.
func refused(err error) bool {
	var e *openai.Error
	return errors.As(err, &e) && (e.StatusCode == http.StatusBadRequest || e.StatusCode == http.StatusUnprocessableEntity)
}

// explain turns a failure into something the person can act on.
func explain(err error) error {
	var e *openai.Error
	if !errors.As(err, &e) {
		return fmt.Errorf("连不上服务商，检查网络后再试：%w", err)
	}
	said := e.Message
	if said == "" && e.Response != nil && e.Response.Body != nil {
		body, _ := io.ReadAll(io.LimitReader(e.Response.Body, 4<<10))
		said = messageIn(body)
	}
	return statusError(e.StatusCode, said)
}

// messageIn finds the message in an error response. Providers wrap it in
// different ways; the whole body is returned if this is yet another one.
func messageIn(body []byte) string {
	type reply struct {
		Message string `json:"message"`
		Error   struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	var one reply
	if json.Unmarshal(body, &one) != nil {
		var list []reply // Gemini
		if json.Unmarshal(body, &list) != nil || len(list) == 0 {
			return string(body)
		}
		one = list[0]
	}
	return cmp.Or(one.Error.Message, one.Message, string(body))
}

func statusError(code int, said string) error {
	what := "服务商拒绝了请求"
	switch {
	case code == http.StatusUnauthorized,
		code == http.StatusBadRequest && strings.Contains(strings.ToLower(said), "api key"): // Gemini
		what = "API Key 不对，或者没有填"
	case code == http.StatusPaymentRequired:
		what = "账户余额不足"
	case code == http.StatusForbidden:
		what = "没有权限，可能是 Key 不能用这个模型，或所在地区不支持"
	case code == http.StatusNotFound:
		what = "找不到这个模型，换一个再试"
	case code == http.StatusTooManyRequests:
		what = "请求太频繁，或额度已经用完"
	case code >= 500:
		what = "服务商暂时出错，过一会儿再试"
	}
	said = strings.Join(strings.Fields(said), " ")
	if r := []rune(said); len(r) > 300 {
		said = string(r[:300]) + "…"
	}
	if said != "" {
		said = "：" + said
	}
	return fmt.Errorf("%s（%d）%s", what, code, said)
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
	if len(req.Pictures) == 0 {
		messages = append(messages, openai.UserMessage(req.Prompt))
	} else {
		parts := []openai.ChatCompletionContentPartUnionParam{openai.TextContentPart(req.Prompt)}
		for _, p := range req.Pictures {
			parts = append(parts, openai.TextContentPart(p.Label),
				openai.ImageContentPart(openai.ChatCompletionContentPartImageImageURLParam{
					URL: "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(p.JPEG),
				}))
		}
		messages = append(messages, openai.UserMessage(parts))
	}

	params := openai.ChatCompletionNewParams{
		Model:    req.Model,
		Messages: messages,
	}
	variants := c.variants(req)
	remember := c.baseURL + "\n" + req.Model
	try := 0
	if v, ok := accepted.Load(remember); ok {
		try = min(v.(int), len(variants)-1)
	}
	// ask runs one round, in the first way the model accepts.
	ask := func(ctx context.Context, params openai.ChatCompletionNewParams, send func(Delta) bool) (string, []toolCall, error) {
		for {
			v := variants[try]
			if v.temperature && req.Temperature > 0 {
				params.Temperature = openai.Float(req.Temperature)
			} else {
				params.Temperature = param.Opt[float64]{}
			}
			var opts []option.RequestOption
			if v.quiet.Field != "" {
				opts = append(opts, option.WithJSONSet(v.quiet.Field, v.quiet.Value))
			}
			text, calls, err := c.streamOnce(ctx, params, opts, send)
			if err == nil {
				accepted.Store(remember, try)
				return text, calls, nil
			}
			if ctx.Err() != nil || !refused(err) || try == len(variants)-1 {
				return "", nil, err
			}
			try++
		}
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

		rounds := req.MaxRounds
		if rounds == 0 {
			rounds = maxToolRounds
		}
		for round := 0; ; round++ {
			if len(req.Tools) > 0 && round == rounds {
				params.ToolChoice = openai.ChatCompletionToolChoiceOptionUnionParam{
					OfAuto: openai.String("none"),
				}
			}
			text, calls, err := ask(ctx, params, send)
			if ctx.Err() != nil {
				return // the user's doing, not a failure
			}
			if err != nil {
				var cut Incomplete
				if !errors.As(err, &cut) {
					err = explain(err)
				}
				send(Delta{Err: err})
				return
			}
			if len(calls) == 0 || req.CallTool == nil || round >= rounds {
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
	finish := ""
	for stream.Next() {
		chunk := stream.Current()
		if len(chunk.Choices) == 0 {
			continue
		}
		finish = cmp.Or(chunk.Choices[0].FinishReason, finish)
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
	if err := brokenOff(finish); err != nil {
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
