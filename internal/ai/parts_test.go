package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

func join(pieces []piece) string {
	var sb strings.Builder
	for _, p := range pieces {
		sb.WriteString(p.before + p.text)
	}
	return sb.String()
}

func TestSplitLosesNothing(t *testing.T) {
	para := strings.Repeat("春夜写字。", 100) // 500 characters
	code := "```go\n" + strings.Repeat("x := 1\n\n", 600) + "```"
	table := "| a | b |\n|---|---|\n" + strings.Repeat("| 一 | 二 |\n", 600)
	for name, text := range map[string]string{
		"paragraphs":    strings.Repeat(para+"\n\n", 20),
		"indented":      strings.Repeat("　　"+para+"\n\n\n", 20),
		"windows":       strings.Repeat(para+"\r\n\r\n", 20),
		"single breaks": strings.Repeat(para+"\n", 20),
		"one line":      strings.Repeat(para, 20),
		"code":          para + "\n\n" + code + "\n\n" + strings.Repeat(para+"\n\n", 8),
		"table":         para + "\n\n" + table + "\n" + strings.Repeat(para+"\n\n", 8),
		"open fence":    para + "\n\n```\n" + strings.Repeat(para+"\n\n", 20),
	} {
		pieces := split(text)
		if got := join(pieces); got != strings.TrimSpace(text) {
			t.Errorf("%s: %d characters came back as %d", name, len(text), len(got))
		}
		whole := 0
		for _, p := range pieces {
			if p.text == "" || p.text != strings.TrimSpace(p.text) {
				t.Errorf("%s: piece %.20q is blank or untrimmed", name, p.text)
			}
			if strings.Contains(p.text, code) || strings.Contains(p.text, strings.TrimSpace(table)) {
				whole++
			} else if n := utf8.RuneCountInString(p.text); n > maxPart && name != "one line" && name != "open fence" {
				t.Errorf("%s: a piece has %d characters", name, n)
			}
		}
		if (name == "code" || name == "table") && whole != 1 {
			t.Errorf("%s was cut apart", name)
		}
	}
}

// What a selection command returns takes the place of the text, so all of
// the text has to reach the model.
func TestRewritingLongTextLeavesNothingOut(t *testing.T) {
	var sb strings.Builder
	for i := range 40 {
		fmt.Fprintf(&sb, "段落%d。%s\n\n", i, strings.Repeat("字", 400))
	}
	for _, id := range []string{"polish", EditCommand} {
		cmd, _ := FindCommand(id)
		parts, err := cmd.Parts(sb.String(), "改短")
		if err != nil || len(parts) < 2 {
			t.Fatalf("%s: %d parts, %v", id, len(parts), err)
		}
		all := ""
		for _, p := range parts {
			all += p.Prompt
		}
		for i := range 40 {
			if strings.Count(all, fmt.Sprintf("段落%d。", i)) != 1 {
				t.Errorf("%s: paragraph %d is not there once", id, i)
			}
		}
		if strings.Contains(all, "省略") {
			t.Errorf("%s: text was left out", id)
		}
	}
	title, _ := FindCommand("title")
	if parts, _ := title.Parts(sb.String(), ""); len(parts) != 1 || !strings.Contains(parts[0].Prompt, "省略") {
		t.Error("a command that only reads the text should get it shortened")
	}
}

// answers serves each request the next answer, with its finish reason.
func answers(t *testing.T, all ...[2]string) *httptest.Server {
	t.Helper()
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if asked == len(all) {
			t.Error("asked again after a part failed")
			return
		}
		a := all[asked]
		asked++
		w.Header().Set("Content-Type", "text/event-stream")
		for _, c := range a[0] {
			text, _ := json.Marshal(string(c))
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%s}}]}\n\n", text)
		}
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":%q}]}\n\n", a[1])
		// Some providers follow it with a chunk that has only the usage.
		io.WriteString(w, "data: {\"choices\":[],\"usage\":{\"total_tokens\":1}}\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv
}

func collect(t *testing.T, url string, parts []Part) (text string, done bool, err error) {
	t.Helper()
	deltas, err := NewClient(url, "k").StreamParts(context.Background(), Request{Model: "m"}, parts)
	if err != nil {
		t.Fatal(err)
	}
	for d := range deltas {
		if d.Reset {
			text = ""
		}
		text += d.Text
		done = done || d.Done
		if d.Err != nil {
			err = d.Err
		}
	}
	return text, done, err
}

func TestPartsAreJoinedAsTheyWere(t *testing.T) {
	srv := answers(t, [2]string{"\n甲\n\n乙\n", "stop"}, [2]string{"  丙", "stop"})
	text, done, err := collect(t, srv.URL, []Part{{Prompt: "1"}, {Before: "\n\n\n　　", Prompt: "2"}})
	if text != "甲\n\n乙\n\n\n　　丙" || !done || err != nil {
		t.Errorf("got %q, done %v, %v", text, done, err)
	}
}

func TestBrokenOffAnswersAreNotDone(t *testing.T) {
	two := []Part{{Prompt: "1"}, {Before: "\n\n", Prompt: "2"}, {Before: "\n\n", Prompt: "3"}}
	for _, c := range []struct {
		parts   []Part
		answers [][2]string
		text    string
	}{
		{two[:1], [][2]string{{"半", "length"}}, "半"},
		{two[:1], [][2]string{{"半", "content_filter"}}, "半"},
		{two, [][2]string{{"甲", "stop"}, {"半", "length"}}, "甲\n\n半"},
		{two, [][2]string{{"甲", "stop"}, {"", "stop"}}, "甲\n\n"},
	} {
		text, done, err := collect(t, answers(t, c.answers...).URL, c.parts)
		var cut Incomplete
		if text != c.text || done || !errors.As(err, &cut) {
			t.Errorf("%v: got %q, done %v, %v", c.answers, text, done, err)
		}
	}
}

// Text before a tool call is taken back, but not the parts before it.
func TestResetKeepsEarlierParts(t *testing.T) {
	deltas := make(chan Delta, 5)
	for _, d := range []Delta{{Text: "我查一下"}, {Reset: true}, {Text: "乙"}, {Done: true}} {
		deltas <- d
	}
	shown := "甲\n\n"
	text, ok := passPart(deltas, "甲\n\n", func(d Delta) bool {
		if d.Reset {
			shown = ""
		}
		shown += d.Text
		return true
	})
	if !ok || text != "乙" || shown != "甲\n\n乙" {
		t.Errorf("part %q, shown %q", text, shown)
	}
}
