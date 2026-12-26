package workspace

import (
	"errors"
	"fmt"
	"html"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Pages link to each other as [title](../folder/page.md): plain relative
// paths, which any markdown editor follows. Moving a page here rewrites the
// links that would break.

// pageLinkRe matches an inline link, or an image, which is then passed over:
// the text, the destination and an optional title.
var pageLinkRe = regexp.MustCompile(
	`(!?)\[((?:[^\[\]\\\n]|\\.|\[[^\[\]\n]*\])*)\]\((<[^<>\n]*>|[^\s()<>]*(?:\([^\s()]*\)[^\s()<>]*)*)(\s+"[^"\n]*")?\)`)

var fenceRe = regexp.MustCompile("^(?:`{3,}|~{3,})")

// pageDest reads a link's destination as the relative path of a page.
func pageDest(dest string) (path, fragment string, ok bool) {
	dest = strings.TrimSuffix(strings.TrimPrefix(dest, "<"), ">")
	dest = html.UnescapeString(dest)
	if i := strings.IndexByte(dest, '#'); i >= 0 {
		dest, fragment = dest[:i], dest[i:]
	}
	if u, err := url.Parse(dest); err == nil && u.Scheme != "" {
		return "", "", false
	}
	if dec, err := url.PathUnescape(dest); err == nil {
		dest = dec
	}
	if strings.HasPrefix(dest, "/") || !isMarkdown(dest) {
		return "", "", false
	}
	return filepath.FromSlash(dest), fragment, true
}

var destEscaper = strings.NewReplacer("%", "%25", " ", "%20", "(", "%28", ")", "%29",
	"<", "%3C", ">", "%3E", "#", "%23", "?", "%3F", "&", "%26", `\`, "%5C")

// LinkDest writes a relative path as a link's destination, escaping only
// what markdown needs so that it stays readable.
func LinkDest(rel string) string { return destEscaper.Replace(filepath.ToSlash(rel)) }

type pageLink struct{ text, path, fragment string }

// editLinks passes each link to a page to fn, which may change it.
func editLinks(body string, fn func(l *pageLink) bool) string {
	var out strings.Builder
	fence := "" // what opened the code block we are in
	for line := range strings.Lines(body) {
		t := strings.TrimLeft(line, " \t>")
		if mark := fenceRe.FindString(t); fence == "" && mark != "" {
			fence = mark
		} else if fence != "" {
			// Closed by at least as many of the same, and nothing else.
			if strings.HasPrefix(mark, fence) && strings.TrimSpace(t[len(mark):]) == "" {
				fence = ""
			}
		} else if strings.Contains(line, "](") {
			line = pageLinkRe.ReplaceAllStringFunc(line, func(m string) string {
				sub := pageLinkRe.FindStringSubmatch(m)
				path, fragment, ok := pageDest(sub[3])
				if sub[1] != "" || !ok {
					return m
				}
				l := pageLink{sub[2], path, fragment}
				if !fn(&l) {
					return m
				}
				return "[" + l.text + "](" + LinkDest(l.path) + l.fragment + sub[4] + ")"
			})
		}
		out.WriteString(line)
	}
	return out.String()
}

// PageLinks lists the index keys of the pages an entry links to.
func (w *Workspace) PageLinks(e Entry) []string {
	var out []string
	editLinks(e.Post.Body, func(l *pageLink) bool {
		key := w.Key(filepath.Join(filepath.Dir(e.Path), l.path))
		if key != e.RelPath && !slices.Contains(out, key) {
			out = append(out, key)
		}
		return false
	})
	return out
}

// Moved is a file or folder that is now somewhere else.
type Moved struct{ From, To string }

func moveTo(path string, moves []Moved, back bool) string {
	for _, m := range moves {
		from, to := m.From, m.To
		if back {
			from, to = to, from
		}
		if rel, err := filepath.Rel(from, path); err == nil && within(from, path) {
			return filepath.Join(to, rel)
		}
	}
	return path
}

// Relink rewrites links between pages after files were moved, and returns
// the files it changed. A file that cannot be written does not keep the
// others from being updated.
func (w *Workspace) Relink(moves ...Moved) ([]string, error) {
	var changed []string
	var failed []error
	err := filepath.WalkDir(w.PostsDir(), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != w.PostsDir() && skipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".md") {
			return nil
		}
		was := moveTo(path, moves, true)
		ok, err := w.rewriteBody(path, func(l *pageLink) bool {
			target := filepath.Join(filepath.Dir(was), l.path)
			now := moveTo(target, moves, false)
			rel, err := filepath.Rel(filepath.Dir(path), now)
			if err != nil || rel == filepath.Clean(l.path) || !exists(now) {
				return false
			}
			l.path = rel
			return true
		})
		if ok {
			changed = append(changed, path)
		}
		if err != nil {
			failed = append(failed, err)
		}
		return nil
	})
	return changed, errors.Join(append(failed, err)...)
}

// linkText is a title written as the text of a link.
func linkText(title string) string {
	return strings.NewReplacer(`\`, `\\`, "[", `\[`, "]", `\]`).Replace(title)
}

// Retitle updates links to target that show its old title. It reports
// whether the file at path was changed.
func (w *Workspace) Retitle(path, target, from, to string) (bool, error) {
	return w.rewriteBody(path, func(l *pageLink) bool {
		if filepath.Join(filepath.Dir(path), l.path) != target || l.text != linkText(from) {
			return false
		}
		l.text = linkText(to)
		return true
	})
}

// rewriteBody edits the links in a file, leaving every other byte alone.
func (w *Workspace) rewriteBody(path string, fn func(l *pageLink) bool) (bool, error) {
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return false, nil // a link would be replaced by a file
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false, nil
	}
	post, err := ParsePost(data)
	if err != nil {
		return false, nil // not readable as an article, so not one we link up
	}
	body := editLinks(post.Body, fn)
	if body == post.Body {
		return false, nil
	}
	out := append(data[:len(data)-len(post.Body):len(data)-len(post.Body)], body...)
	w.markSelfWritten(path, HashContent(out))
	if err := WriteAtomic(path, out, 0o644); err != nil {
		return false, fmt.Errorf("update links in %s: %w", filepath.Base(path), err)
	}
	return true, nil
}

// SubpagesDir is the folder holding the pages under a page: the one of the
// same name beside it. A database stands on its own.
func SubpagesDir(page string) string { return strings.TrimSuffix(page, filepath.Ext(page)) }

func hasSubpages(page string) bool {
	info, err := os.Lstat(SubpagesDir(page))
	return err == nil && info.IsDir() && !isDatabase(SubpagesDir(page))
}

// MovePage is MovePost for a page together with the pages under it.
func (w *Workspace) MovePage(from, dir, name string, images []string) (string, []Moved, error) {
	if IsOutside(w.Key(from)) {
		return "", nil, Invalid("从别处打开的文件不能在这里移动")
	}
	name, err := CleanName(strings.TrimSuffix(name, ".md"))
	if err != nil {
		return "", nil, err
	}
	sub, withSub := SubpagesDir(from), hasSubpages(from)
	if withSub && within(sub, dir) {
		return "", nil, Invalid("不能把页面移动到它自己里面")
	}
	// A folder of that name counts too: what is in it would end up under
	// this page.
	taken := func(base string) bool {
		page, folder := filepath.Join(dir, base+".md"), filepath.Join(dir, base)
		return exists(page) && !sameFile(page, from) || exists(folder) && !sameFile(folder, sub)
	}
	base := name
	for i := 2; taken(base); i++ {
		if dir == filepath.Dir(from) {
			return "", nil, Invalid("已经有叫「%s」的页面或文件夹", name)
		}
		base = fmt.Sprintf("%s-%d", name, i)
	}
	newSub := filepath.Join(dir, base)
	if !withSub || newSub == sub {
		to, err := w.MovePost(from, dir, base, images)
		return to, []Moved{{from, to}}, err
	}
	// Images of the page's own that are in the folder keep showing only if
	// the folder keeps its name.
	var except []string
	if base == filepath.Base(sub) {
		except = append(except, from)
	}
	if err := w.imagesUsedAbove(sub, except...); err != nil {
		return "", nil, err
	}
	// The folder first: images of the page that are in it then stay put.
	if err := w.renameDir(sub, newSub); err != nil {
		return "", nil, err
	}
	to, err := w.MovePost(from, dir, base, images)
	if err != nil {
		if back := w.renameDir(newSub, sub); back != nil {
			return "", nil, fmt.Errorf("%w; moving the folder back: %v", err, back)
		}
		return "", nil, err
	}
	return to, []Moved{{from, to}, {sub, newSub}}, nil
}
