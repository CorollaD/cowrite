package ai

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Scope says what text a command operates on.
type Scope string

const (
	ScopeSelection Scope = "selection" // the highlighted text
	ScopeDocument  Scope = "document"  // the whole post
	ScopeCursor    Scope = "cursor"    // everything before the cursor
)

// Command is one AI action offered in the editor.
type Command struct {
	ID          string  `json:"id"`
	Label       string  `json:"label"`
	Scope       Scope   `json:"scope"`
	Temperature float64 `json:"-"`
	System      string  `json:"-"`
	Template    string  `json:"-"`
}

// maxContext bounds how much of a document is sent upstream at once. For
// commands that only read it, long posts are trimmed from the middle so the
// beginning and end, which carry the most signal about voice and topic, both
// survive. Commands that rewrite it work in parts; see Command.Parts.
const maxContext = 6000

// maxRefContext bounds a single @-referenced file sent in full to ask so
// normal articles can be edited without losing the middle.
const maxRefContext = 24000

// Ref is a file referenced with @filename in an ask prompt.
type Ref struct {
	Title string `json:"title"`
	Path  string `json:"path,omitempty"`
	Body  string `json:"body"`
}

// Commands are the actions the editor exposes.
//
// Each prompt is explicit about preserving markdown and the author's
// meaning: models otherwise flatten structure and quietly rewrite intent.
var Commands = []Command{
	{
		ID:          "polish",
		Label:       "润色",
		Scope:       ScopeSelection,
		Temperature: 0.6,
		System:      "你是一位经验丰富的中文文字编辑，擅长在不改变原意的前提下把文字打磨得更精炼、顺畅、有表现力。",
		Template: `请对下面这段文字进行实质性润色，明显提升可读性与表达质感。

润色方向：
- 删去啰嗦、重复和空洞的表达，去掉冗余词
- 理顺拗口、生硬或过长的句子，调整语序与节奏，让行文更自然流畅
- 用更准确、贴切的动词和措辞替换平淡或生硬的说法
- 修正错别字、语病和不当标点

要求：
- 务必切实优化表达，不要原样照抄原文
- 保持原意和事实不变，不要增加原文没有的信息
- 保留所有 Markdown 标记（标题、列表、加粗、链接、图片、代码等）和段落结构
- 保持原有的语言（中文就用中文，英文就用英文）
- 只输出润色后的文字，不要解释、不要加引号

原文：
{{.Text}}`,
	},
	{
		ID:          "continue",
		Label:       "续写",
		Scope:       ScopeCursor,
		Temperature: 0.7,
		System:      "你是一位中文写作助手，擅长模仿作者已有的语气继续往下写。",
		Template: `下面是一篇文章目前写到的部分。请接着往下写。

要求：
- 模仿已有的语气、人称和节奏
- 接着最后一句自然往下写，不要重复已有内容
- 用 Markdown 格式
- 只输出续写的部分

已有内容：
{{.Text}}`,
	},
	{
		ID:          "title",
		Label:       "起标题",
		Scope:       ScopeDocument,
		Temperature: 0.8,
		System:      "你是一位擅长起标题的编辑。",
		Template: `根据下面这篇文章，给出 5 个候选标题。

要求：
- 每行一个，前面不要编号、不要符号
- 具体、有信息量，不要用"浅谈""漫谈"这类套话
- 控制在 30 字以内

文章：
{{.Text}}`,
	},
	{
		ID:          "summary",
		Label:       "摘要",
		Scope:       ScopeDocument,
		Temperature: 0.3,
		System:      "你是一位中文编辑。",
		Template: `给下面这篇文章写一段摘要。

要求：
- 不超过 120 字（公众号摘要字段的上限）
- 说清楚文章讲了什么，不要用"本文介绍了"这类开头
- 只输出摘要本身

文章：
{{.Text}}`,
	},
	{
		ID:          EditCommand,
		Label:       "改写",
		Scope:       ScopeSelection,
		Temperature: 0.5,
		System:      "你是一位中文写作编辑，严格按照要求修改文字。",
		Template: `按下面的要求修改这段文字。

修改要求：
{{.Instruction}}

其他要求：
- 切实落实修改要求，不要原样照抄原文（除非要求本身说明无需改动）
- 不要增加原文没有的事实
- 保留所有 Markdown 标记（包括图片）和段落结构
- 保持原有的语言（除非修改要求另有指定）
- 只输出修改后的文字，不要解释、不要加引号

原文：
{{.Text}}`,
	},
	{
		ID:          AskCommand,
		Label:       "问 AI",
		Scope:       ScopeDocument,
		Temperature: 0.7,
		System:      "你是一位中文写作助手。根据用户要求直接输出可放入文章的 Markdown 正文，不要客套、不要解释（除非用户明确要求解释或讨论）。",
		Template:    `{{.Instruction}}`,
	},
	{
		// Its system prompt also gets the skill for writing skills.
		ID:          SkillCommand,
		Label:       "起草 Skill",
		Scope:       ScopeDocument,
		Temperature: 0.4,
		System:      "你帮用户把写作要求整理成一份 SKILL.md。",
		Template: `按下面的描述或范文，起草一份 SKILL.md。只输出文件内容。

{{.Text}}`,
	},
}

// AskCommand writes or answers according to the person's own prompt, with
// the current article as optional context.
const AskCommand = "ask"

// SkillCommand drafts a skill from a description or samples.
const SkillCommand = "skill"

// EditCommand changes text as the person asks, in their own words.
const EditCommand = "edit"

func FindCommand(id string) (Command, bool) {
	for _, c := range Commands {
		if c.ID == id {
			return c, true
		}
	}
	return Command{}, false
}

// Parts fills in the command's template, with instruction for what the
// person asked for.
//
// The result of a selection command takes the place of the text, so a long
// text is worked on in several parts: leaving any of it out would delete it
// from the article. The other commands only read the text, and make do with
// its beginning and end.
func (c Command) Parts(text, instruction string) ([]Part, error) {
	return c.PartsWithRefs(text, instruction, nil)
}

// PartsWithRefs fills in the command's template, optionally including files
// referenced with @filename in the AI dialog.
func (c Command) PartsWithRefs(text, instruction string, refs []Ref) ([]Part, error) {
	text = strings.TrimSpace(text)
	if c.ID == AskCommand {
		inst := strings.TrimSpace(instruction)
		if inst == "" {
			return nil, fmt.Errorf("没有说要写什么")
		}
		if len(refs) > 0 {
			return []Part{{Prompt: buildAskWithRefs(text, inst, refs)}}, nil
		}
		if text == "" {
			return []Part{{Prompt: inst}}, nil
		}
		return []Part{{Prompt: fmt.Sprintf("下面是当前文章的内容，供参考：\n\n%s\n\n请按下面的要求生成内容（只输出可直接放进文章的部分）：\n%s", Truncate(text), inst)}}, nil
	}
	if text == "" {
		return nil, fmt.Errorf("没有选中或可用的文字")
	}
	fill := func(text string) string {
		return strings.NewReplacer("{{.Text}}", text,
			"{{.Instruction}}", strings.TrimSpace(instruction)).Replace(c.Template)
	}
	if c.Scope != ScopeSelection {
		return []Part{{Prompt: fill(Truncate(text))}}, nil
	}
	if utf8.RuneCountInString(text) <= maxContext {
		return []Part{{Prompt: fill(text)}}, nil
	}
	pieces := split(text)
	parts := make([]Part, len(pieces))
	for i, p := range pieces {
		parts[i] = Part{Before: p.before, Prompt: fmt.Sprintf(partNote, len(pieces), i+1) + fill(p.text)}
	}
	return parts, nil
}

// partNote keeps the model from rounding off each part as if it were a
// whole article.
const partNote = "这是一篇长文，分成 %d 部分处理，下面是第 %d 部分。只处理这一部分，不要补开头、结尾或总结。\n\n"

func buildAskWithRefs(current, instruction string, refs []Ref) string {
	var sb strings.Builder
	limit := maxContext
	if len(refs) == 1 {
		limit = maxRefContext
	}
	for i, r := range refs {
		if i > 0 {
			sb.WriteString("\n\n")
		}
		label := strings.TrimSpace(r.Title)
		if label == "" {
			label = strings.TrimSpace(r.Path)
		}
		fmt.Fprintf(&sb, "以下是通过 @ 引用的文件「%s」的内容：\n\n%s", label, truncateTo(strings.TrimSpace(r.Body), limit))
	}
	if current != "" && (len(refs) != 1 || current != strings.TrimSpace(refs[0].Body)) {
		fmt.Fprintf(&sb, "\n\n以下是当前打开文章的内容，供参考：\n\n%s", Truncate(current))
	}
	fmt.Fprintf(&sb, `

请按下面的要求处理：
- 如果用户要求修改或重写上面 @ 引用的文件，请直接输出修改后的该文件完整 Markdown 正文，保留原有结构与 Markdown 标记，不要漏掉未要求改动的部分，也不要原样照抄需要改动的内容
- 如果用户只是参考该文件在当前文章中生成一段内容，请只输出可直接插入当前文章的 Markdown 正文
- 只输出正文内容，不要解释、不要加引号

用户要求：
%s`, instruction)
	return sb.String()
}

// Truncate keeps a long document within the context budget, cutting from
// the middle and saying so rather than silently losing the ending.
func Truncate(s string) string { return truncateTo(s, maxContext) }

func truncateTo(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	head := limit / 2
	tail := limit - head
	return string(r[:head]) +
		"\n\n……（此处省略中间部分）……\n\n" +
		string(r[len(r)-tail:])
}
