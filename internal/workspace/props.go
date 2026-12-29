package workspace

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// Date is a day without a time. YAML reads 2026-01-02 as a moment and would
// write it back as 2026-01-02T00:00:00Z, so days are kept as they were.
type Date string

func (d Date) MarshalYAML() (any, error) {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!timestamp", Value: string(d)}, nil
}

const dayLayout = "2006-01-02"

var dayRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

func asDate(s string) (Date, bool) {
	if !dayRe.MatchString(s) {
		return "", false
	}
	_, err := time.Parse(dayLayout, s)
	return Date(s), err == nil
}

// keepDays turns the midnights YAML made of plain days back into days.
func keepDays(v any) any {
	switch v := v.(type) {
	case time.Time:
		if h, m, s := v.Clock(); h == 0 && m == 0 && s == 0 && v.Nanosecond() == 0 && v.Location() == time.UTC {
			return Date(v.Format(dayLayout))
		}
	case []any:
		for i := range v {
			v[i] = keepDays(v[i])
		}
	case map[string]any:
		for k := range v {
			v[k] = keepDays(v[k])
		}
	}
	return v
}

const iconField = "icon"

// Fields of the front matter with a meaning of their own, which cannot be
// used as the name of a property.
var reservedFields = []string{"id", "title", "created", "updated", "tags", "cover", iconField, summaryField}

// PropName checks a name for a page property.
func PropName(name string) (string, error) {
	name = strings.TrimSpace(name)
	switch {
	case name == "":
		return "", Invalid("属性名不能为空")
	case utf8.RuneCountInString(name) > 50 || strings.ContainsAny(name, "\r\n\t"):
		return "", Invalid("属性名太长，或带有换行")
	case slices.Contains(reservedFields, strings.ToLower(name)):
		return "", Invalid("「%s」是保留的名字，换一个", name)
	}
	return name, nil
}

// Icon is the page's emoji.
func (p *Post) Icon() string {
	s, _ := p.Meta.Extra[iconField].(string)
	return s
}

func (p *Post) setExtra(name string, v any) {
	if v == nil || v == "" {
		delete(p.Meta.Extra, name)
		return
	}
	if p.Meta.Extra == nil {
		p.Meta.Extra = map[string]any{}
	}
	p.Meta.Extra[name] = v
}

// SetIcon sets the page's emoji; empty removes it.
func (p *Post) SetIcon(s string) error {
	if len(s) > 64 || strings.ContainsAny(s, "<>\r\n") {
		return Invalid("图标只能是一个表情")
	}
	p.setExtra(iconField, s)
	return nil
}

// Props are the page's own properties: the front matter fields without a
// fixed meaning, as far as they are plain values or lists of them.
func (p *Post) Props() map[string]any {
	out := map[string]any{}
	for name, v := range p.Meta.Extra {
		if name == iconField || name == summaryField {
			continue
		}
		if v, ok := plainValue(v); ok {
			out[name] = v
		}
	}
	return out
}

func plainValue(v any) (any, bool) {
	switch v := v.(type) {
	case string, bool, int, int64, uint64, float64:
		return v, true
	case Date:
		return string(v), true
	case time.Time:
		return v.Format(time.RFC3339), true
	case []any:
		out := make([]string, 0, len(v))
		for _, x := range v {
			switch x := x.(type) {
			case string:
				out = append(out, x)
			case Date:
				out = append(out, string(x))
			case int:
				out = append(out, strconv.Itoa(x))
			case float64, bool:
				b, _ := json.Marshal(x)
				out = append(out, string(b))
			default:
				return nil, false
			}
		}
		return out, true
	}
	return nil, false
}

// SetProp sets a property to a value from JSON; nil or empty removes it.
func (p *Post) SetProp(name string, v any) error {
	name, err := PropName(name)
	if err != nil {
		return err
	}
	switch x := v.(type) {
	case nil, bool, float64:
	case string:
		if len(x) > 20000 {
			return Invalid("「%s」的内容太长", name)
		}
		if d, ok := asDate(x); ok {
			v = d
		}
	case []any:
		list := make([]any, 0, len(x))
		for _, item := range x {
			s, ok := item.(string)
			if !ok {
				return Invalid("「%s」的值不对", name)
			}
			if s = strings.TrimSpace(s); s != "" && !slices.Contains(list, any(s)) {
				list = append(list, s)
			}
		}
		v = list
		if len(list) == 0 {
			v = nil
		}
	default:
		return Invalid("「%s」的值不对", name)
	}
	p.setExtra(name, v)
	return nil
}

var titleField = regexp.MustCompile(`(?m)^title:[ \t]*\S`)

// SetTitle changes the heading the title is taken from, adding one if the
// body does not start with any.
func (p *Post) SetTitle(title string) error {
	if p.keep != nil && titleField.Match(p.keep.head) {
		return Invalid("这个文件的标题写在开头的 front matter 里，请在那里改")
	}
	title = strings.Join(strings.Fields(title), " ")
	if title == "" {
		title = "无标题"
	}
	p.Meta.Title = title
	lines := strings.SplitAfter(p.Body, "\n")
	for i, line := range lines {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		if t == "#" || strings.HasPrefix(t, "# ") {
			lines[i] = "# " + title + "\n"
			p.Body = strings.Join(lines, "")
			return nil
		}
		break
	}
	p.Body = "# " + title + "\n\n" + p.Body
	return nil
}
