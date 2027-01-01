package voice

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Actions that are not one fixed operation. Everything else an Intent can
// name is in intentPhrases or aiIntents, and is carried out by voice.js.
const (
	ActionPrompt = "prompt" // hand the words to the model as they are
	ActionEdit   = "edit"   // the same, but about text that already exists
	ActionOpen   = "open"   // open the article named by Arg
	ActionSearch = "search" // look for Arg in all articles
)

// Intent is what a spoken command asks for.
type Intent struct {
	Action string `json:"action"`
	// Arg is the article to open or the words to search for.
	Arg string `json:"arg,omitempty"`
	// Whole says the entire article was named, whatever is selected.
	Whole bool `json:"whole,omitempty"`
}

// intentPhrases are operations by everything that may be said for them, as
// normalizeCommand leaves it. Only a whole utterance counts: "保存" saves,
// while "写一段怎么保存照片" is something to write.
var intentPhrases = phraseIndex(map[string]string{
	"apply":    "采纳 采用 采纳建议 采用建议 采纳结果 应用 应用建议 应用到文档 插入 插入文档 用这个 就用这个 就这样 替换 apply accept useit insert",
	"discard":  "丢弃 放弃 不要 不要了 不用了 丢弃建议 丢掉 算了 discard nevermind",
	"stop":     "停 停止 停下 停下来 别写了 不要写了 停止生成 暂停 stop",
	"cancel":   "取消 cancel",
	"confirm":  "确认 确定 确认删除 确认发送 确认恢复 确认保存 确认安装 确认执行 是的确认 confirm",
	"exit":     "退出 退出语音 退出语音操作 结束语音 关闭语音 停止聆听 别听了 exit stoplistening",
	"close":    "关闭 关掉 关闭窗口 关掉窗口 关闭这个窗口 关上 close closewindow",
	"compare":  "对比 看对比 显示对比 预览建议 先预览 compare showchanges",
	"undo":     "撤销 撤回 撤销上一步 撤回上一步 undo",
	"redo":     "重做 恢复上一步 redo",
	"save":     "保存 保存文章 存盘 save",
	"new":      "新建 新建文章 新建一篇 新建一篇文章 新文章 newarticle newpost",
	"template": "从模板新建 打开模板 模板",
	"settings": "设置 打开设置 settings opensettings",
	"publish":  "发布 发布文章 打开发布 publish",
	"export":   "导出 导出文章 export",
	"history":  "版本历史 历史版本 打开版本历史 打开历史版本 查看历史版本 查看版本历史 history",
	"board":    "发布看板 看板 打开看板 打开发布看板",
	"trash":    "回收站 打开回收站 trash",
	"copy":     "复制到公众号",
	"sidebar":  "侧栏 侧边栏 打开侧栏 关闭侧栏 收起侧栏 展开侧栏 打开侧边栏 关闭侧边栏 收起侧边栏 展开侧边栏 sidebar",
	"outline":  "目录 本页目录 打开目录 关闭目录 收起目录 展开目录 outline",
	"preview":  "预览 分栏预览 打开预览 关闭预览 preview",
	"markdown": "markdown模式 切换到markdown 切换到markdown模式 源码模式",
	"rich":     "富文本 富文本模式 切换到富文本 切换到富文本模式",
	"focus":    "专注 专注模式 进入专注模式 切换到专注模式 focusmode",
})

func phraseIndex(byAction map[string]string) map[string]string {
	out := map[string]string{}
	for action, phrases := range byAction {
		for _, p := range strings.Fields(phrases) {
			out[p] = action
		}
	}
	return out
}

// Ways to name what a command is about: the whole article, or this part.
const (
	wholeText = `全文|整篇|整篇文章|这篇文章|文章|本文|这篇`
	someText  = `这段|这一段|这段话|这段文字|这句|这句话|选中的文字|选中文字|选中的部分|选区`
	textNames = `(?:` + wholeText + `|` + someText + `)?`
)

// aiIntents are the model's built-in commands. Anything said beyond the
// plain command ("润色得口语一点") is a request of its own and goes to the
// model in full.
var aiIntents = []struct {
	action string
	re     *regexp.Regexp
}{
	{"polish", regexp.MustCompile(`^(?:把|对|将)?` + textNames + `(?:进行)?(?:润色|打磨|优化)(?:一下|一遍|下)?` + textNames + `$|^polish(?:this|it)?$`)},
	{"continue", regexp.MustCompile(`^(?:续写|接着写|继续写|往下写|接着往下写|继续往下写)(?:一段|一下|下去)?$|^continue(?:writing)?$`)},
	{"title", regexp.MustCompile(`^(?:给|为)?` + textNames + `(?:起|取|想|拟)(?:个|一个|几个|一下)?标题$|^suggest(?:a)?titles?$`)},
	{"summary", regexp.MustCompile(`^(?:给|为|把)?` + textNames + `(?:(?:写|生成|做)(?:个|一个|一段)?)?(?:摘要|总结成摘要)$|^summari[sz]e(?:this|it)?$`)},
}

var wholeNamed = regexp.MustCompile(`全文|整篇|这篇|文章|本文`)

var (
	leadingFiller  = regexp.MustCompile(`^(?:嗯|呃|额|啊|那个|那|请|麻烦|帮我|帮忙|给我|你|please)`)
	trailingFiller = regexp.MustCompile(`(?:吧|吗|呗|啊|呀|哦|谢谢|一下|please)$`)
	openPrefix     = regexp.MustCompile(`^(?:打开文章|打开)`)
	searchPrefix   = regexp.MustCompile(`^(?:搜索一下|搜索|搜一下|searchfor|search)`)
	// Asking for something new, even if it is about changing things.
	writesNew = regexp.MustCompile(`^(?:再)?(?:写|列|生成|起草|想|解释|分析|介绍|给出|围绕|根据|总结|回答|为什么|什么|怎么|如何)`)
)

// maxArg is how long a title or search can be, in characters. More than
// that after "打开" is a sentence that happens to start with the word.
const maxArg = 30

// normalizeCommand leaves only the words of an utterance: the recognizer
// adds punctuation, spaces and capitals as it sees fit.
func normalizeCommand(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
	return s
}

// strip removes re from s as long as it matches and something is left.
func strip(s string, re *regexp.Regexp) string {
	for {
		next := re.ReplaceAllString(s, "")
		if next == s || next == "" {
			return s
		}
		s = next
	}
}

// ParseIntent tells what a spoken command asks for. What is not a known
// operation is a prompt for the model, so nothing said is ever dropped.
func ParseIntent(transcript string) Intent {
	words := strip(normalizeCommand(transcript), leadingFiller)
	// As said first: "不要了" must not lose its ending before it is looked up.
	for _, t := range []string{words, strip(words, trailingFiller)} {
		if action, ok := intentPhrases[t]; ok {
			return Intent{Action: action}
		}
		for _, ai := range aiIntents {
			if ai.re.MatchString(t) {
				return Intent{Action: ai.action, Whole: wholeNamed.MatchString(t)}
			}
		}
	}
	for _, p := range []struct {
		action string
		re     *regexp.Regexp
	}{{ActionOpen, openPrefix}, {ActionSearch, searchPrefix}} {
		arg := p.re.ReplaceAllString(words, "")
		if arg != "" && arg != words && utf8.RuneCountInString(arg) <= maxArg {
			return Intent{Action: p.action, Arg: arg}
		}
	}
	if !writesNew.MatchString(words) && readsAsEdit(words) {
		return Intent{Action: ActionEdit, Whole: wholeNamed.MatchString(words)}
	}
	return Intent{Action: ActionPrompt}
}

// readsAsEdit is LooksLikeInstruction without its limit on length, which is
// there to tell commands from dictation; here everything is a command.
func readsAsEdit(words string) bool {
	for _, hint := range instructionHints {
		if strings.Contains(words, hint) {
			return true
		}
	}
	return false
}
