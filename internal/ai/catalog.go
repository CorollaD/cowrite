// Package ai talks to OpenAI-compatible chat and transcription endpoints.
//
// Providers are described as data rather than code: every endpoint cowrite
// speaks to uses the OpenAI wire format, so a provider is just a base URL,
// a model name and how it authenticates. Adding one is a table entry.
package ai

import "slices"

// AuthKind describes what a provider needs before it can be used.
type AuthKind string

const (
	// AuthNone is a provider that works with no credential at all: a local
	// server, or a gateway that is open by default.
	AuthNone AuthKind = "none"
	// AuthAPIKey is a key the user pastes in, held in the OS keyring.
	AuthAPIKey AuthKind = "api_key"
	// AuthOptional is a key that only some of these servers ask for.
	AuthOptional AuthKind = "optional"
)

// SelfHosted is the provider whose address the person fills in.
const SelfHosted = "selfhosted"

// Quiet is the request field that keeps a reasoning model from thinking, or
// from thinking long. There is no common one, and most providers refuse a
// request with a field they do not know.
type Quiet struct {
	Field string
	Value any
}

var (
	QuietThinkingOff   = Quiet{"thinking", map[string]string{"type": "disabled"}}
	QuietThinkingFalse = Quiet{"enable_thinking", false}
	QuietEffortNone    = Quiet{"reasoning_effort", "none"}
	QuietEffortLow     = Quiet{"reasoning_effort", "low"}
	// QuietTemplate is what vLLM, SGLang and llama.cpp take, whatever the
	// model; one whose template has no such switch ignores it.
	QuietTemplate = Quiet{"chat_template_kwargs", map[string]bool{"enable_thinking": false}}
)

// Provider is one configurable endpoint.
type Provider struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	BaseURL string   `json:"baseURL"`
	Auth    AuthKind `json:"auth"`
	// Models are suggestions shown in the picker. Any model string the
	// endpoint accepts still works, since this is not a closed list.
	Models []string `json:"models"`
	// VoiceModels are the same for transcription.
	VoiceModels []string `json:"voiceModels,omitempty"`
	// Retired maps models the provider no longer serves to what replaces
	// them, so that settings saved earlier keep working.
	Retired map[string]string `json:"-"`
	// Quiet is how to ask this provider's models not to think first.
	Quiet Quiet `json:"-"`
	// KeyURL is where to get a key, or the program for a local provider.
	KeyURL string `json:"keyURL"`
	// Free marks providers that cost the user nothing to start using,
	// which is what the zero-config default is chosen from.
	Free bool `json:"free"`
	// Notes explains the tradeoff to the user in the settings UI.
	Notes string `json:"notes"`
	// Chat and Voice say what this provider can actually do. DeepSeek has
	// no speech API at all, so offering it for transcription only produces
	// a 404 the user cannot diagnose.
	Chat  bool `json:"chat"`
	Voice bool `json:"voice"`
	// Custom marks a provider that is not OpenAI-compatible and needs its
	// own fields in the settings UI.
	Custom string `json:"custom,omitempty"`
}

// Catalog is the built-in provider list, in the order shown.
//
// Model names go out of date: providers retire them within a year or so.
// These were checked against each provider's documentation in December 2026.
// The settings page can fetch the current list from the provider.
var Catalog = []Provider{
	{
		ID:     "local",
		Name:   "本地离线（SenseVoice）",
		Auth:   AuthNone,
		Custom: "local",
		Free:   true,
		Notes:  "完全本地离线运行，内置 Silero VAD 静音切分和 SenseVoice-Small (int8)，免费且音频不出本机。",
		KeyURL: "https://github.com/k2-fsa/sherpa-onnx/releases/tag/asr-models",
		Voice:  true,
	},
	{
		ID:      "ollama",
		Name:    "Ollama",
		BaseURL: "http://127.0.0.1:11434/v1",
		Auth:    AuthNone,
		Models:  []string{"qwen3", "gemma3"},
		Free:    true,
		Notes:   "完全本地运行，不花钱、不联网、稿件不出本机。需要先装 Ollama 并拉一个模型。",
		KeyURL:  "https://ollama.com",
		Quiet:   QuietEffortNone,
		Chat:    true,
	},
	{
		ID:      "lmstudio",
		Name:    "LM Studio",
		BaseURL: "http://127.0.0.1:1234/v1",
		Auth:    AuthNone,
		Free:    true,
		Notes:   "同样本地运行，带图形界面，适合不想用命令行的用户。需要在软件里加载模型并启动本地服务。",
		KeyURL:  "https://lmstudio.ai",
		Chat:    true,
	},
	{
		ID:     SelfHosted,
		Name:   "自建服务",
		Auth:   AuthOptional,
		Custom: SelfHosted,
		Notes:  "自己部署在服务器上的模型，接口要兼容 OpenAI，例如 vLLM、SGLang、llama.cpp，或转写用的 faster-whisper、FunASR。经过公网的请用 https，否则 Key 和内容都是明文传输。",
		Chat:   true,
		Voice:  true,
	},
	{
		ID:      "deepseek",
		Name:    "DeepSeek",
		BaseURL: "https://api.deepseek.com/v1",
		Auth:    AuthAPIKey,
		Models:  []string{"deepseek-flash", "deepseek-v4-pro"},
		Retired: map[string]string{
			"deepseek-chat":     "deepseek-flash",
			"deepseek-reasoner": "deepseek-flash",
		},
		Notes:  "中文写作质量好且便宜，国内直连，推荐作为日常主力。",
		KeyURL: "https://platform.deepseek.com/api_keys",
		Quiet:  QuietThinkingOff,
		Chat:   true,
	},
	{
		ID:      "zhipu",
		Name:    "智谱 GLM",
		BaseURL: "https://open.bigmodel.cn/api/paas/v4",
		Auth:    AuthAPIKey,
		Models:  []string{"glm-4.7-flash", "glm-5.3-flash", "glm-5.4"},
		Free:    true,
		Notes:   "国内直连。glm-4.7-flash 免费，glm-5.4 质量最好。",
		KeyURL:  "https://open.bigmodel.cn/usercenter/apikeys",
		Quiet:   QuietThinkingOff,
		Chat:    true,
	},
	{
		ID:      "minimax",
		Name:    "MiniMax",
		BaseURL: "https://api.minimax.cn/v1",
		Auth:    AuthAPIKey,
		Models:  []string{"MiniMax-M3.1-Flash", "MiniMax-M4"},
		Notes:   "国内直连，按量付费。这些模型回答前都会先思考，出字会慢一点。",
		KeyURL:  "https://platform.minimax.cn/console/keys",
		Quiet:   QuietEffortLow,
		Chat:    true,
	},
	{
		ID:      "ark",
		Name:    "火山方舟（豆包）",
		BaseURL: "https://ark.cn-beijing.volces.com/api/v3",
		Auth:    AuthAPIKey,
		Models: []string{
			"doubao-seed-2-1-lite-260915",
			"doubao-seed-2-2-turbo-261215",
			"doubao-seed-2-1-pro-260915",
		},
		Notes:  "字节跳动豆包大模型，中文写作质量好，国内直连。要先在控制台开通对应的模型。方舟只有对话，语音识别用「火山引擎」。",
		KeyURL: "https://console.volcengine.com/ark",
		Quiet:  QuietThinkingOff,
		Chat:   true,
	},
	{
		ID:          "siliconflow",
		Name:        "硅基流动",
		BaseURL:     "https://api.siliconflow.cn/v1",
		Auth:        AuthAPIKey,
		Models:      []string{"deepseek-ai/DeepSeek-V4.1-Flash", "zai-org/GLM-5.3-Flash", "Qwen/Qwen3.8-27B"},
		VoiceModels: []string{"FunAudioLLM/SenseVoiceSmall", "Qwen/Qwen3-ASR-1.7B"},
		Free:        true,
		Notes:       "国内直连，一个 key 用多家开源模型，部分模型免费，也提供语音转写。",
		KeyURL:      "https://cloud.siliconflow.cn/account/ak",
		Quiet:       QuietThinkingFalse,
		Chat:        true,
		Voice:       true,
	},
	{
		ID:      "openai",
		Name:    "OpenAI",
		BaseURL: "https://api.openai.com/v1",
		Auth:    AuthAPIKey,
		Models:  []string{"gpt-6-luna", "gpt-6.1-terra", "gpt-6.2-sol"},
		// whisper-1 shuts down in February 2027.
		VoiceModels: []string{"gpt-transcribe", "whisper-1"},
		Notes:       "质量稳定，按量付费。国内需要能访问 OpenAI 的网络。",
		KeyURL:      "https://platform.openai.com/api-keys",
		Quiet:       QuietEffortNone,
		Chat:        true,
		Voice:       true,
	},
	{
		ID:      "anthropic",
		Name:    "Claude",
		BaseURL: "https://api.anthropic.com/v1",
		Auth:    AuthAPIKey,
		Models:  []string{"claude-sonnet-5-6", "claude-haiku-5-5", "claude-opus-5-6"},
		Notes:   "长文和改写见长，按量付费。国内需要能访问 Anthropic 的网络。",
		KeyURL:  "https://platform.claude.com/keys/api-keys",
		Chat:    true,
	},
	{
		ID:      "gemini",
		Name:    "Gemini",
		BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai",
		Auth:    AuthAPIKey,
		Models:  []string{"gemini-helium", "gemini-3.8-flash", "gemini-4-neon"},
		Free:    true,
		Notes:   "有免费额度（有速率限制）。国内需要能访问 Google 的网络。",
		KeyURL:  "https://aistudio.google.com/apikey",
		Quiet:   QuietEffortLow,
		Chat:    true,
	},
	{
		ID:      "openrouter",
		Name:    "OpenRouter",
		BaseURL: "https://openrouter.ai/api/v1",
		Auth:    AuthAPIKey,
		Models:  []string{"openrouter/free", "z-ai/glm-5.3:free", "deepseek/deepseek-v4.1-flash-1214"},
		Retired: map[string]string{
			"deepseek/deepseek-chat-v3.1:free":       "openrouter/free",
			"qwen/qwen3-235b-a22b:free":              "openrouter/free",
			"meta-llama/llama-3.3-70b-instruct:free": "openrouter/free",
		},
		Free:   true,
		Notes:  "一个 key 通吃几百个模型。openrouter/free 会自动挑一个免费模型，带 :free 后缀的也不计费（有速率限制）。",
		KeyURL: "https://openrouter.ai/keys",
		Quiet:  QuietEffortLow,
		Chat:   true,
	},
	{
		ID:          "groq",
		Name:        "Groq",
		BaseURL:     "https://api.groq.com/openai/v1",
		Auth:        AuthAPIKey,
		Models:      []string{"openai/gpt-oss-120b", "openai/gpt-oss-20b", "qwen/qwen3.8-27b"},
		VoiceModels: []string{"whisper-large-v3-turbo", "whisper-large-v3"},
		Retired: map[string]string{
			"llama-3.3-70b-versatile": "openai/gpt-oss-120b",
			"llama-3.1-8b-instant":    "openai/gpt-oss-20b",
		},
		Free:   true,
		Notes:  "免费额度大、速度极快，语音转写首选。国内需要能访问 Groq 的网络。",
		KeyURL: "https://console.groq.com/keys",
		Quiet:  QuietEffortLow,
		Chat:   true,
		Voice:  true,
	},
	{
		ID:      "volcengine",
		Name:    "火山引擎",
		BaseURL: "", // not OpenAI-compatible; handled by its own client
		Auth:    AuthAPIKey,
		Custom:  "volcengine",
		Notes:   "字节跳动语音识别，中文准确率高。需要在控制台创建应用，填 AppID 和 Access Token。",
		KeyURL:  "https://console.volcengine.com/speech/app",
		Voice:   true,
	},
}

// CurrentModel returns what to use for a saved chat model: the same, unless
// the provider has retired it.
func (p Provider) CurrentModel(model string) string {
	if now, ok := p.Retired[model]; ok {
		return now
	}
	return model
}

// CurrentVoiceModel does the same for a transcription model. Settings saved
// by earlier versions may hold a chat model here, which cannot transcribe.
func (p Provider) CurrentVoiceModel(model string) string {
	_, retired := p.Retired[model]
	if len(p.VoiceModels) > 0 && (retired || slices.Contains(p.Models, model)) {
		return p.VoiceModels[0]
	}
	return model
}

func FindProvider(id string) (Provider, bool) {
	for _, p := range Catalog {
		if p.ID == id {
			return p, true
		}
	}
	return Provider{}, false
}

// FreeProviders returns the providers a user can start with at no cost.
func FreeProviders() []Provider {
	var out []Provider
	for _, p := range Catalog {
		if p.Free {
			out = append(out, p)
		}
	}
	return out
}
