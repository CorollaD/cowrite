package voice

import "testing"

func TestParseIntent(t *testing.T) {
	for said, want := range map[string]Intent{
		// Operations, however the recognizer punctuates them.
		"采纳。":             {Action: "apply"},
		"就用这个吧。":          {Action: "apply"},
		"不要了。":            {Action: "discard"},
		"停！":              {Action: "stop"},
		"取消":              {Action: "cancel"},
		"撤销一下。":           {Action: "undo"},
		"请帮我保存一下。":        {Action: "save"},
		"嗯，新建一篇文章。":       {Action: "new"},
		"打开设置。":           {Action: "settings"},
		"打开回收站":           {Action: "trash"},
		"切换到 Markdown 模式": {Action: "markdown"},
		"Undo.":           {Action: "undo"},

		"确认。":   {Action: "confirm"},
		"退出":    {Action: "exit"},
		"关闭窗口。": {Action: "close"},

		// The model's own commands.
		"润色":                {Action: "polish"},
		"帮我润色一下这段。":         {Action: "polish"},
		"润色全文。":             {Action: "polish", Whole: true},
		"把这篇文章润色一下":         {Action: "polish", Whole: true},
		"接着往下写。":            {Action: "continue"},
		"Continue writing.": {Action: "continue"},
		"给文章起个标题。":          {Action: "title", Whole: true},
		"帮我写个摘要":            {Action: "summary"},

		// With something to look for.
		"打开《春日散记》。": {Action: ActionOpen, Arg: "春日散记"},
		"搜索咖啡。":     {Action: ActionSearch, Arg: "咖啡"},

		// Changes to what is there.
		"改短一点。":        {Action: ActionEdit},
		"润色得口语一点。":     {Action: ActionEdit},
		"把全文翻译成英文。":    {Action: ActionEdit, Whole: true},
		"这一段换成更正式的语气。": {Action: ActionEdit},

		// The rest is for the model, including sentences that only contain
		// the name of an operation.
		"写一段关于春天的开头。":    {Action: ActionPrompt},
		"写一段怎么保存照片":      {Action: ActionPrompt},
		"列一个改革开放的提纲":     {Action: ActionPrompt},
		"为什么大家都喜欢发布会？":   {Action: ActionPrompt},
		"帮我想三个关于停止内耗的观点": {Action: ActionPrompt},
		"打开一扇窗看见外面的雨然后慢慢写到小时候外婆家的院子和那棵很老的桂花树": {Action: ActionPrompt},
	} {
		if got := ParseIntent(said); got != want {
			t.Errorf("ParseIntent(%q) = %+v, want %+v", said, got, want)
		}
	}
}

// What is listed has to survive the clean-up that what is said goes through.
func TestIntentPhrasesAreReachable(t *testing.T) {
	for phrase, action := range intentPhrases {
		if got := ParseIntent(phrase); got.Action != action {
			t.Errorf("ParseIntent(%q) = %q, want %q", phrase, got.Action, action)
		}
	}
}
