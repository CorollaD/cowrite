package ai

import (
	"context"
	"strings"
	"unicode"
	"unicode/utf8"
)

// maxPart bounds one piece of a long text that is being rewritten. It is
// smaller than maxContext because the answer is as long as the piece, and
// models limit what they write more tightly than what they read.
const maxPart = 3000

// Part is one request of a command that takes several.
type Part struct {
	// Before is the white space between this piece and the one before it.
	// It is put back as it was rather than left to the model.
	Before string
	Prompt string
}

type piece struct{ before, text string }

// split cuts text into pieces of about maxPart characters. Nothing is left
// out: the pieces and the white space before them add up to the text, apart
// from the white space around the whole.
//
// It cuts at blank lines, or between lines where a paragraph is too long by
// itself, and never inside a code block, a table or a line. A piece that
// cannot be cut is longer than maxPart.
func split(text string) []piece {
	text = strings.TrimSpace(text)
	var cuts []int
	start, blank, line, pos := 0, 0, 0, 0 // blank and line are the last places to cut
	fence := ""
	lines := strings.SplitAfter(text, "\n")
	for i, l := range lines {
		pos += len(l)
		for utf8.RuneCountInString(text[start:pos]) > maxPart && max(blank, line) > start {
			if blank > start {
				start = blank
			} else {
				start = line
			}
			cuts = append(cuts, start)
		}
		fence = fenceAfter(fence, l)
		switch {
		case fence != "":
		case strings.TrimSpace(l) == "":
			blank = pos
		case !isTableRow(l) || i+1 == len(lines) || !isTableRow(lines[i+1]):
			line = pos
		}
	}

	var out []piece
	from, before := 0, ""
	for _, to := range append(cuts, len(text)) {
		s := text[from:to]
		from = to
		core := strings.TrimLeftFunc(s, unicode.IsSpace)
		before += s[:len(s)-len(core)]
		if core == "" {
			continue
		}
		trimmed := strings.TrimRightFunc(core, unicode.IsSpace)
		out = append(out, piece{before, trimmed})
		before = core[len(trimmed):]
	}
	return out
}

func isTableRow(line string) bool { return strings.HasPrefix(strings.TrimSpace(line), "|") }

// fenceAfter returns the marker of the code block that is open after line,
// given the one that was open before it.
func fenceAfter(open, line string) string {
	line = strings.TrimSpace(line)
	if open != "" {
		if strings.HasPrefix(line, open) && strings.Trim(line, open[:1]) == "" {
			return ""
		}
		return open
	}
	for _, c := range []string{"`", "~"} {
		rest := strings.TrimLeft(line, c)
		// Backticks after the marker make it inline code instead.
		if n := len(line) - len(rest); n >= 3 && (c == "~" || !strings.Contains(rest, c)) {
			return line[:n]
		}
	}
	return ""
}

// StreamParts asks for each part in turn and streams the answers as one
// text. It stops at the first part that fails, since a text with a piece
// missing must not pass for a whole one.
func (c *Client) StreamParts(ctx context.Context, req Request, parts []Part) (<-chan Delta, error) {
	if len(parts) == 1 {
		req.Prompt = parts[0].Prompt
	}
	if len(parts) < 2 {
		return c.Stream(ctx, req)
	}
	req.Prompt = parts[0].Prompt
	first, err := c.Stream(ctx, req)
	if err != nil {
		return nil, err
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
		var whole strings.Builder // the parts that are finished
		for i, p := range parts {
			if !send(Delta{Part: i + 1}) {
				return
			}
			deltas := first
			if i > 0 {
				req.Prompt = p.Prompt
				if deltas, err = c.Stream(ctx, req); err != nil {
					send(Delta{Err: err})
					return
				}
				whole.WriteString(p.Before)
				if !send(Delta{Text: p.Before}) {
					return
				}
			}
			text, ok := passPart(deltas, whole.String(), send)
			if !ok {
				return
			}
			whole.WriteString(text)
		}
		send(Delta{Done: true})
	}()
	return out, nil
}

// passPart passes on the answer to one part without the white space around
// it, and returns it. before is what the earlier parts came to.
func passPart(deltas <-chan Delta, before string, send func(Delta) bool) (string, bool) {
	var text strings.Builder
	space := "" // held back until something follows it
	for d := range deltas {
		switch {
		case d.Err != nil:
			send(d)
			return "", false
		case d.Done:
			if text.Len() == 0 {
				send(Delta{Err: Incomplete("模型没有返回内容，换一个再试")})
				return "", false
			}
			return text.String(), true
		case d.Reset:
			// Starts the whole text over, but only this part is to be.
			text.Reset()
			space = ""
			if !send(d) || !send(Delta{Text: before}) {
				return "", false
			}
		default:
			s := space + d.Text
			if text.Len() == 0 {
				s = strings.TrimLeftFunc(s, unicode.IsSpace)
			}
			core := strings.TrimRightFunc(s, unicode.IsSpace)
			space = s[len(core):]
			if core == "" {
				continue
			}
			text.WriteString(core)
			if !send(Delta{Text: core}) {
				return "", false
			}
		}
	}
	return "", false // stopped
}
