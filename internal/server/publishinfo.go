package server

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/corollad/cowrite/internal/publish/browser"
	"github.com/corollad/cowrite/internal/store"
	"github.com/corollad/cowrite/internal/workspace"
	"github.com/go-chi/chi/v5"
)

// settingOutsideMeta holds the covers and summaries given to files opened
// from outside the workspace. Those files belong to something else, so
// their front matter is left as it is.
const settingOutsideMeta = "posts.outside_meta"

// outsideMeta has only what differs from the file's own front matter.
type outsideMeta struct {
	Cover   *string `json:"cover,omitempty"`
	Summary *string `json:"summary,omitempty"`
}

func (s *Server) outsideMetas() (map[string]outsideMeta, error) {
	raw, err := s.db.GetSetting(settingOutsideMeta)
	if err != nil {
		return nil, err
	}
	all := map[string]outsideMeta{}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &all); err != nil {
			s.log.Warn("covers of opened files are damaged", "err", err)
			return map[string]outsideMeta{}, nil
		}
	}
	return all, nil
}

// metaOf returns the tags, cover and summary an article goes out with.
func (s *Server) metaOf(p *store.Post, post *workspace.Post) (postMeta, error) {
	m := postMeta{Tags: post.Meta.Tags, Cover: post.Meta.Cover, Summary: post.Summary()}
	if m.Tags == nil {
		m.Tags = []string{}
	}
	if !workspace.IsOutside(p.Path) {
		return m, nil
	}
	all, err := s.outsideMetas()
	if err != nil {
		return m, err
	}
	o := all[p.ID]
	if o.Cover != nil {
		m.Cover = *o.Cover
	}
	if o.Summary != nil {
		m.Summary = *o.Summary
	}
	return m, nil
}

// saveOutsideMeta keeps the cover and summary of a file opened from outside.
func (s *Server) saveOutsideMeta(p *store.Post, post *workspace.Post, m postMeta) error {
	all, err := s.outsideMetas()
	if err != nil {
		return err
	}
	var o outsideMeta
	if m.Cover != post.Meta.Cover {
		o.Cover = &m.Cover
	}
	if m.Summary != post.Summary() {
		o.Summary = &m.Summary
	}
	if all[p.ID] = o; o == (outsideMeta{}) {
		delete(all, p.ID)
	}
	raw, err := json.Marshal(all)
	if err != nil {
		return err
	}
	return s.db.SetSetting(settingOutsideMeta, string(raw))
}

// moveOutsideMeta carries covers and summaries over to new IDs.
func (s *Server) moveOutsideMeta(ids map[string]string) error {
	all, err := s.outsideMetas()
	if err != nil {
		return err
	}
	// Taken out first: a new ID may be the old one of another file.
	moved, changed := map[string]outsideMeta{}, false
	for from, to := range ids {
		if o, ok := all[from]; ok {
			moved[to] = o
		}
	}
	for from, to := range ids {
		for _, id := range []string{from, to} { // to: of a file that used to be there
			if _, ok := all[id]; ok {
				delete(all, id)
				changed = true
			}
		}
	}
	if !changed {
		return nil
	}
	maps.Copy(all, moved)
	raw, err := json.Marshal(all)
	if err != nil {
		return err
	}
	return s.db.SetSetting(settingOutsideMeta, string(raw))
}

// Covers uploaded for files opened from outside are kept with cowrite's own
// data: the file does not mention them, so beside it they would be litter.
const keptCoverPrefix = "cowrite:"

var keptCoverName = regexp.MustCompile(`^[0-9a-f]{16}\.(png|jpg|gif|webp)$`)

func (s *Server) coversDir() string { return filepath.Join(s.ws.MetaDir(), "covers") }

// readCover loads a cover, which is an image beside the post or one that
// cowrite keeps.
func (s *Server) readCover(cover, postDir string) ([]byte, string, bool) {
	return s.readCoverIn(cover, postDir, postDir)
}

func (s *Server) readCoverIn(cover, postDir, rootDir string) ([]byte, string, bool) {
	if name, ok := strings.CutPrefix(cover, keptCoverPrefix); ok {
		if !keptCoverName.MatchString(name) {
			return nil, "", false
		}
		return readLocalImage(name, s.coversDir())
	}
	if cover == "" {
		return nil, "", false
	}
	return readLocalImageIn(cover, postDir, rootDir)
}

type publishInfo struct {
	Title       string `json:"title"`
	TitleLength int    `json:"titleLength"`
	Words       int    `json:"words"`
	postMeta
	// CoverMissing says that a cover is set but its file cannot be read.
	CoverMissing bool `json:"coverMissing"`
	// FirstImage is a local image from the text, to offer as the cover.
	FirstImage string `json:"firstImage"`
	// MissingImages are named in the text but not on this computer.
	MissingImages []string `json:"missingImages"`
	// For posts of pictures: how many there are, and the length of the text
	// that goes with them.
	NoteImages int `json:"noteImages"`
	NoteLength int `json:"noteLength"`
}

// handlePublishInfo tells what an article would go out with, so that what
// is missing shows before it is sent rather than after.
func (s *Server) handlePublishInfo(w http.ResponseWriter, r *http.Request) {
	p, err := s.db.GetPost(chi.URLParam(r, "id"))
	if err != nil {
		s.failPostLookup(w, err)
		return
	}
	path := s.ws.Abs(p.Path)
	e, err := s.ws.Load(path)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "read post file", err)
		return
	}
	info := publishInfo{
		Title: e.Post.Meta.Title, TitleLength: utf8.RuneCountInString(e.Post.Meta.Title),
		Words: p.WordCount, MissingImages: []string{},
	}
	if info.postMeta, err = s.metaOf(p, e.Post); err != nil {
		s.fail(w, http.StatusInternalServerError, "read publish info", err)
		return
	}
	dir := filepath.Dir(path)
	rootDir := s.imageRoot(p)
	cover, ct, ok := s.readCoverIn(info.Cover, dir, rootDir)
	info.CoverMissing = info.Cover != "" && !ok
	c, err := s.composeIn(e.Post.Body, e.Post.Meta.Title, dir, rootDir, false)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "render post", err)
		return
	}
	info.NoteImages = len(noteImages(c, browser.Image{Type: ct, Data: cover}))
	info.NoteLength = utf8.RuneCountInString(c.caption())
	seen := map[string]bool{}
	workspace.EditImages(e.Post.Body, func(src string) string {
		if isRemoteImage(src) || seen[src] {
			return src
		}
		seen[src] = true
		if _, ct, ok := readLocalImageIn(src, dir, rootDir); !ok {
			info.MissingImages = append(info.MissingImages, src)
		} else if info.FirstImage == "" && ct != "image/svg+xml" {
			info.FirstImage = src
		}
		return src
	})
	writeJSON(w, http.StatusOK, info)
}

var errCoverUnreadable = errors.New("封面图找不到了，请重新添加")
