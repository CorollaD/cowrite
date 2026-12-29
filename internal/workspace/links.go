package workspace

import (
	"bytes"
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
	"unicode/utf8"
)

// Pages link to each other as [title](../folder/page.md): plain relative
// paths, which any markdown editor follows. Moving a page here rewrites the
// links that would break.

// pageLinkRe matches an inline link, or an image, which is then passed over:
// the text, the destination and an optional title.
var pageLinkRe = regexp.MustCompile(
	`(!?)\[((?:[^\[\]\\\n]|\\.|\[[^\[\]\n]*\])*)\]\((<[^<>\n]*>|[^\s()<>]*(?:\([^\s()]*\)[^\s()<>]*)*)(\s+"[^"\n]*")?\)`)

var fenceRe = regexp.MustCompile("^(?:`{3,}|~{3,})")

// localDest reads a link's destination as the relative path of a file.
func localDest(dest string) (path, fragment string, ok bool) {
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
	if dest == "" || strings.HasPrefix(dest, "/") {
		return "", "", false
	}
	return filepath.FromSlash(dest), fragment, true
}

var destEscaper = strings.NewReplacer("%", "%25", " ", "%20", "(", "%28", ")", "%29",
	"<", "%3C", ">", "%3E", "#", "%23", "?", "%3F", "&", "%26", `\`, "%5C")

// LinkDest writes a relative path as a link's destination, escaping only
// what markdown needs so that it stays readable.
func LinkDest(rel string) string { return destEscaper.Replace(filepath.ToSlash(rel)) }

type pageLink struct {
	text, path, fragment string
	page                 bool // not an image or some other file
}

// editLinks passes each link to a page to fn, which may change it.
func editLinks(body string, fn func(l *pageLink) bool) string {
	return editAllLinks(body, func(l *pageLink) bool { return l.page && fn(l) })
}

// editAllLinks is editLinks for images and links to other files as well.
func editAllLinks(body string, fn func(l *pageLink) bool) string {
	return editLines(body, func(line string) string {
		if !strings.Contains(line, "](") {
			return line
		}
		return pageLinkRe.ReplaceAllStringFunc(line, func(m string) string {
			sub := pageLinkRe.FindStringSubmatch(m)
			path, fragment, ok := localDest(sub[3])
			if !ok {
				return m
			}
			l := pageLink{sub[2], path, fragment, sub[1] == "" && isMarkdown(path)}
			if !fn(&l) {
				return m
			}
			return sub[1] + "[" + l.text + "](" + LinkDest(l.path) + l.fragment + sub[4] + ")"
		})
	})
}

// imageRes match the ways to give an image's address, each in its second
// group: in place, as an <img> tag, and as a definition further down.
var imageRes = []*regexp.Regexp{
	regexp.MustCompile(`(!\[(?:[^\[\]\\\n]|\\.|\[[^\[\]\n]*\])*\]\(\s*)(<[^<>\n]+>|[^\s()<>]+(?:\([^\s()]*\)[^\s()<>]*)*)`),
	regexp.MustCompile(`(<img\b[^>]*?\ssrc=")([^"\n]+)`),
	regexp.MustCompile(`(?i)^( {0,3}\[[^\[\]\n]+\]:\s*)(<[^<>\n]+\.(?:png|jpe?g|gif|webp|svg|bmp|avif)>|\S+\.(?:png|jpe?g|gif|webp|svg|bmp|avif))(?:\s|$)`),
}

// EditImages passes the address of each image in a markdown text to fn, as
// it would be in HTML, and puts what fn returns in its place. An address
// that comes back the same is left as it was written.
func EditImages(body string, fn func(src string) string) string {
	return editLines(body, func(line string) string {
		for _, re := range imageRes {
			var out strings.Builder
			done := 0
			for _, m := range re.FindAllStringSubmatchIndex(line, -1) {
				written := line[m[4]:m[5]]
				src := html.UnescapeString(strings.TrimSuffix(strings.TrimPrefix(written, "<"), ">"))
				if now := fn(src); now != src {
					written = now
				}
				out.WriteString(line[done:m[4]] + written)
				done = m[5]
			}
			line = out.String() + line[done:]
		}
		return line
	})
}

// editLines passes each line outside of code blocks to fn, which may
// change it.
func editLines(body string, fn func(line string) string) string {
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
		} else {
			line = fn(line)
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

// MovedPath is where a path is after moves.
func MovedPath(path string, moves []Moved) string { return moveTo(path, moves, false) }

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

// Relink rewrites links after files were moved, and returns the files it
// changed. A file that cannot be written does not keep the others from
// being updated. Moves in the posts tree concern the posts, and moves of
// opened files what is opened.
func (w *Workspace) Relink(moves ...Moved) ([]string, error) {
	var changed []string
	var failed []error
	seen := map[string]bool{} // opened folders may contain each other
	visit := func(path string, _ fs.DirEntry) error {
		if seen[path] || !isMarkdown(path) || !w.Includes(path) {
			return nil
		}
		seen[path] = true
		was := moveTo(path, moves, true)
		ok, err := w.rewriteBody(path, func(l *pageLink) bool {
			target := filepath.Join(filepath.Dir(was), l.path)
			now := moveTo(target, moves, false)
			if was == path && now == target {
				return false
			}
			rel, err := filepath.Rel(filepath.Dir(path), now)
			if err != nil || rel == filepath.Clean(l.path) || !exists(now) {
				return false
			}
			if !l.page && sameContent(filepath.Join(filepath.Dir(path), l.path), now) {
				return false // an image that came along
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
	}
	posts := Opened{Path: w.PostsDir(), Dir: true}
	roots := []Opened{posts}
	if len(moves) > 0 && IsOutside(w.Key(moves[0].To)) {
		roots = w.Opened()
	}
	for _, root := range roots {
		if err := root.walk(visit, nil); err != nil {
			failed = append(failed, err)
		}
	}
	return changed, errors.Join(failed...)
}

// sameContent reports whether two paths have files that are alike.
func sameContent(a, b string) bool {
	x, err := os.Stat(a)
	if err != nil || !x.Mode().IsRegular() {
		return false
	}
	y, err := os.Stat(b)
	if err != nil || !y.Mode().IsRegular() || x.Size() != y.Size() {
		return false
	}
	if os.SameFile(x, y) {
		return true
	}
	p, err := os.ReadFile(a)
	if err != nil {
		return false
	}
	q, err := os.ReadFile(b)
	return err == nil && bytes.Equal(p, q)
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
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false, nil // a link would be replaced by a file
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false, nil
	}
	var old string
	mode := fs.FileMode(0o644)
	if IsOutside(w.Key(path)) {
		if len(data) > maxOpenedFile || !utf8.Valid(data) {
			return false, nil
		}
		_, body := splitOutside(data)
		old, mode = string(body), info.Mode().Perm()
	} else {
		post, err := ParsePost(data)
		if err != nil {
			return false, nil // not readable as an article, so not one we link up
		}
		old = post.Body
	}
	body := editAllLinks(old, fn)
	if body == old {
		return false, nil
	}
	out := append(data[:len(data)-len(old):len(data)-len(old)], body...)
	w.markSelfWritten(path, HashContent(out))
	if err := WriteAtomic(path, out, mode); err != nil {
		return false, fmt.Errorf("update links in %s: %w", filepath.Base(path), err)
	}
	return true, nil
}

// SubpagesDir is the folder holding the pages under a page: the one of the
// same name beside it. A database stands on its own.
func SubpagesDir(page string) string { return strings.TrimSuffix(page, filepath.Ext(page)) }

// hasSubpages reports whether a page has a folder that goes where it goes.
// In an opened folder that takes an article in it: beside server.md, server
// may well be a program.
func (w *Workspace) hasSubpages(page string) bool {
	dir := SubpagesDir(page)
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	if !IsOutside(w.Key(page)) {
		return !isDatabase(dir)
	}
	if w.openedRoot(dir) == "" {
		return false
	}
	found := errors.New("found")
	return Opened{Path: dir, Dir: true}.walk(func(string, fs.DirEntry) error { return found }, nil) != nil
}

// MovePage is MovePost for a page together with the pages under it.
func (w *Workspace) MovePage(from, dir, name string, images []string) (string, []Moved, error) {
	if err := w.sameSide(from, dir); err != nil {
		return "", nil, err
	}
	name, err := pageName(from, name)
	if err != nil {
		return "", nil, err
	}
	sub, withSub := SubpagesDir(from), w.hasSubpages(from)
	if withSub && within(sub, dir) {
		return "", nil, Invalid("不能把页面移动到它自己里面")
	}
	if info, err := os.Lstat(from); err == nil && !info.Mode().IsRegular() {
		return "", nil, Invalid("「%s」是指向别处的链接，不能在这里移动", filepath.Base(from))
	}
	// A folder of that name counts too: what is in it would end up under
	// this page.
	taken := func(base string) bool {
		page, folder := filepath.Join(dir, base+filepath.Ext(from)), filepath.Join(dir, base)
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
