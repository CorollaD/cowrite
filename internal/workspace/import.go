package workspace

import (
	"bytes"
	"errors"
	"fmt"
	"html"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/unicode"
	"gopkg.in/yaml.v3"
)

// Import copies files into the posts tree. Everything is gathered in a
// staging directory first, so one that fails halfway leaves nothing behind.
type Import struct {
	w     *Workspace
	name  string
	stage string
	posts []importedPost

	Images  int
	Skipped []SkippedFile
}

type importedPost struct {
	path string // relative to the staging directory
	post *Post
}

// SkippedFile is a file that was not imported, and why.
type SkippedFile struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

const (
	maxImportText  = 10 << 20
	maxImportImage = 20 << 20
)

var importImageExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true,
	".webp": true, ".svg": true, ".bmp": true, ".avif": true,
}

// NewImport starts an import. With a name, the files become a folder of
// that name with their layout kept, which keeps relative image links
// working; without one, each is filed like a new post.
func (w *Workspace) NewImport(name string) (*Import, error) {
	stage, err := os.MkdirTemp(w.MetaDir(), "import-")
	if err != nil {
		return nil, fmt.Errorf("start import: %w", err)
	}
	return &Import{w: w, name: name, stage: stage}, nil
}

// Discard removes what is left of the staging directory.
func (im *Import) Discard() { _ = os.RemoveAll(im.stage) }

// Add takes in one file. Files that cannot be imported are noted in
// Skipped; an error means the import as a whole cannot go on.
func (im *Import) Add(name string, modified time.Time, r io.Reader) error {
	skip := func(reason string) error {
		im.Skipped = append(im.Skipped, SkippedFile{name, reason})
		return nil
	}
	rel := filepath.FromSlash(path.Clean(name))
	if !filepath.IsLocal(rel) || rel == "." || strings.HasPrefix(rel, ".") ||
		strings.Contains(filepath.ToSlash(rel), "/.") {
		return skip("路径无效")
	}

	ext := strings.ToLower(filepath.Ext(rel))
	limit, isText := int64(maxImportImage), IsText(rel)
	switch {
	case isText:
		limit = maxImportText
	case !importImageExts[ext]:
		return skip("不支持的格式")
	}
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return fmt.Errorf("read upload: %w", err)
	}
	if int64(len(data)) > limit {
		return skip("文件太大")
	}

	if !isText {
		if err := im.write(rel, data); err != nil {
			return err
		}
		im.Images++
		return nil
	}

	text, err := decodeText(data)
	if err != nil {
		return skip("认不出文字编码")
	}
	post := parseImported(text)
	// Always a new identity: the original may be a post here already.
	updated := post.Meta.Updated
	post.Meta.ID = ""
	if post.Meta.Title == "" && strings.TrimSpace(post.Body) == "" {
		post.Meta.Title = strings.TrimSuffix(filepath.Base(rel), filepath.Ext(rel))
	}
	post.EnsureIDs(modified)
	if !updated.IsZero() {
		post.Meta.Updated = updated
	}
	encoded, err := post.Bytes()
	if err != nil {
		return err
	}
	// notes.md and notes.txt may sit side by side.
	stem := strings.TrimSuffix(rel, filepath.Ext(rel))
	rel = stem + ".md"
	for i := 2; exists(filepath.Join(im.stage, rel)); i++ {
		rel = fmt.Sprintf("%s-%d.md", stem, i)
	}
	if err := im.write(rel, encoded); err != nil {
		return err
	}
	im.posts = append(im.posts, importedPost{rel, post})
	return nil
}

func (im *Import) write(rel string, data []byte) error {
	dest := filepath.Join(im.stage, rel)
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return fmt.Errorf("import %s: %w", rel, err)
	}
	if err := os.WriteFile(dest, data, 0o644); err != nil {
		return fmt.Errorf("import %s: %w", rel, err)
	}
	return nil
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, os.ErrNotExist)
}

// Finish moves the files into the posts tree, and also reports how many
// local images the posts refer to that did not come with them. With no
// posts there is nothing to keep, and it returns none.
func (im *Import) Finish() (entries []*Entry, missing int, err error) {
	if len(im.posts) == 0 {
		return nil, 0, nil
	}
	for _, p := range im.posts {
		dir := filepath.Dir(filepath.Join(im.stage, p.path))
		for _, src := range localImages(p.post.Body) {
			if im.name == "" || !within(dir, filepath.Join(dir, src)) || !exists(filepath.Join(dir, src)) {
				missing++
			}
		}
	}

	if im.name == "" {
		for _, p := range im.posts {
			e, err := im.w.Save(im.w.NewPostPath(p.post.Meta.Title), p.post, "")
			if err != nil {
				return entries, missing, err
			}
			entries = append(entries, e)
		}
		return entries, missing, nil
	}

	base := folderName(im.name)
	dest := filepath.Join(im.w.PostsDir(), base)
	for i := 2; exists(dest) || besidePage(dest) != nil; i++ {
		dest = filepath.Join(im.w.PostsDir(), fmt.Sprintf("%s-%d", base, i))
	}
	for _, p := range im.posts {
		data, err := p.post.Bytes()
		if err != nil {
			return nil, missing, err
		}
		im.w.markSelfWritten(filepath.Join(dest, p.path), HashContent(data))
	}
	// MkdirTemp makes it private; the posts tree is not.
	if err := os.Chmod(im.stage, 0o755); err != nil {
		return nil, missing, err
	}
	if err := os.Rename(im.stage, dest); err != nil {
		return nil, missing, fmt.Errorf("move import into place: %w", err)
	}
	for _, p := range im.posts {
		e, err := im.w.Load(filepath.Join(dest, p.path))
		if err != nil {
			return entries, missing, err
		}
		entries = append(entries, e)
	}
	return entries, missing, nil
}

var unsafeName = regexp.MustCompile(`[\x00-\x1f<>:"/\\|?*]+`)

// folderName makes a name usable as a folder on every system.
func folderName(name string) string {
	name = strings.Trim(unsafeName.ReplaceAllString(name, "-"), " .-")
	if r := []rune(name); len(r) > 60 {
		name = strings.TrimSpace(string(r[:60]))
	}
	if name == "" || !filepath.IsLocal(name) {
		return "导入"
	}
	return name
}

// decodeText converts the encodings Chinese text files come in to UTF-8.
func decodeText(data []byte) (string, error) {
	var enc encoding.Encoding
	switch {
	case bytes.HasPrefix(data, []byte("\xff\xfe")), bytes.HasPrefix(data, []byte("\xfe\xff")):
		enc = unicode.UTF16(unicode.LittleEndian, unicode.ExpectBOM)
	case utf8.Valid(data):
	default:
		enc = simplifiedchinese.GB18030
	}
	if enc != nil {
		var err error
		if data, err = enc.NewDecoder().Bytes(data); err != nil {
			return "", err
		}
	}
	text := string(bytes.TrimPrefix(data, utf8BOM))
	// What is not text in any of them decodes to these.
	if strings.ContainsRune(text, 0) || strings.ContainsRune(text, utf8.RuneError) {
		return "", errors.New("not text")
	}
	return strings.ReplaceAll(text, "\r\n", "\n"), nil
}

// parseImported is ParsePost for files written by other tools, whose front
// matter may hold the same fields in other forms.
func parseImported(text string) *Post {
	if post, err := ParsePost([]byte(text)); err == nil {
		return post
	}
	head, body := splitOutside([]byte(text))
	post := &Post{Body: string(body)}
	fields := map[string]any{}
	inner := strings.TrimSpace(strings.Trim(strings.TrimSpace(string(head)), "-"))
	if len(head) == 0 || yaml.Unmarshal([]byte(inner), &fields) != nil {
		post.Body = text // not front matter we can read; lose nothing
		return post
	}
	if v, ok := fields["title"]; ok {
		post.Meta.Title = fmt.Sprint(v)
	}
	switch v := fields["tags"].(type) {
	case string:
		post.Meta.Tags = strings.FieldsFunc(v, func(r rune) bool { return strings.ContainsRune(",， ", r) })
	case []any:
		for _, t := range v {
			post.Meta.Tags = append(post.Meta.Tags, fmt.Sprint(t))
		}
	}
	for _, own := range []string{"id", "title", "tags", "created", "updated", "cover"} {
		delete(fields, own)
	}
	if len(fields) > 0 {
		post.Meta.Extra = fields
	}
	return post
}

var localImageRe = regexp.MustCompile(`!\[[^\]]*\]\(\s*(?:<([^>\n]+)>|([^)\s]+))|<img\b[^>]*?\ssrc="([^"]+)"`)

// localImages lists the image files a post refers to by path.
func localImages(body string) []string {
	var out []string
	for _, m := range localImageRe.FindAllStringSubmatch(body, -1) {
		src := html.UnescapeString(m[1] + m[2] + m[3])
		if u, err := url.Parse(src); err == nil && u.Scheme != "" || strings.HasPrefix(src, "//") {
			continue
		}
		if dec, err := url.PathUnescape(src); err == nil {
			src = dec
		}
		out = append(out, filepath.FromSlash(src))
	}
	return out
}
