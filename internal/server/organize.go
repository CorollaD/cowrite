package server

import (
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/corollad/cowrite/internal/render"
	"github.com/corollad/cowrite/internal/store"
	"github.com/corollad/cowrite/internal/workspace"
	"github.com/go-chi/chi/v5"
)

// settingMarks holds what the user has noted about articles: favourites and
// their stage on the publishing board. It is about how they work rather
// than the text, so it stays out of the files.
const settingMarks = "posts.marks"

type postMark struct {
	Favorite bool   `json:"favorite,omitempty"`
	Stage    string `json:"stage,omitempty"`
	StagedAt int64  `json:"stagedAt,omitempty"`
}

const (
	stageDraft     = "draft"
	stageReady     = "ready"
	stageSent      = "sent" // on a platform, but not known to be out there
	stagePublished = "published"
)

func (s *Server) marks() (map[string]postMark, error) {
	raw, err := s.db.GetSetting(settingMarks)
	if err != nil {
		return nil, err
	}
	marks := map[string]postMark{}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &marks); err != nil {
			s.log.Warn("marks on posts are damaged", "err", err)
			return map[string]postMark{}, nil
		}
	}
	return marks, nil
}

type publishedOn struct {
	ID       int64  `json:"id"`
	Platform string `json:"platform"`
	At       int64  `json:"at"`
	// Pending says that nobody has confirmed it is out; URL is the
	// article's address if it is and that was given.
	Pending bool   `json:"pending,omitempty"`
	URL     string `json:"url,omitempty"`
	// Changed says the article was edited after it went there.
	Changed bool `json:"changed,omitempty"`
}

// postItem is a post in the app's list.
type postItem struct {
	postSummary
	Favorite  bool          `json:"favorite,omitempty"`
	Stage     string        `json:"stage"`
	Published []publishedOn `json:"published,omitempty"`
}

func (s *Server) listItems() ([]postItem, error) {
	posts, err := s.db.ListPosts()
	if err != nil {
		return nil, err
	}
	marks, err := s.marks()
	if err != nil {
		return nil, err
	}
	records, err := s.db.LatestPublishes()
	if err != nil {
		return nil, err
	}
	out := make([]postItem, 0, len(posts))
	for _, p := range posts {
		m := marks[p.ID]
		item := postItem{postSummary: summarize(p), Favorite: m.Favorite, Stage: m.Stage}
		for _, r := range records[p.ID] {
			on := publishedOn{
				ID: r.ID, Platform: r.Platform, At: r.CreatedAt, Changed: r.ContentHash != p.ContentHash,
			}
			// What was decided by hand holds until the next publish.
			byHand := m.Stage != "" && r.CreatedAt <= m.StagedAt
			switch {
			case r.Status == store.StatusPublished:
				on.URL = r.RemoteURL
			case byHand && m.Stage == stagePublished:
			default:
				on.Pending = true
			}
			item.Published = append(item.Published, on)
			switch {
			case byHand:
			case on.Pending:
				item.Stage = stageSent
			case item.Stage != stageSent:
				item.Stage = stagePublished
			}
		}
		if item.Stage == "" {
			item.Stage = stageDraft
		}
		out = append(out, item)
	}
	return out, nil
}

// handleMarkPost changes only the fields the request has.
func (s *Server) handleMarkPost(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Favorite *bool   `json:"favorite"`
		Stage    *string `json:"stage"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.fail(w, http.StatusBadRequest, "invalid request body", err)
		return
	}
	if req.Stage != nil && !slices.Contains([]string{stageDraft, stageReady, stageSent, stagePublished}, *req.Stage) {
		s.fail(w, http.StatusBadRequest, "unknown stage", nil)
		return
	}
	id := chi.URLParam(r, "id")
	if _, err := s.db.GetPost(id); err != nil {
		s.failPostLookup(w, err)
		return
	}
	if req.Stage != nil && *req.Stage == stagePublished {
		if err := s.db.ConfirmPublishes(id); err != nil {
			s.fail(w, http.StatusInternalServerError, "confirm publishes", err)
			return
		}
	}
	err := s.editMark(id, func(m *postMark) {
		if req.Favorite != nil {
			m.Favorite = *req.Favorite
		}
		if req.Stage != nil {
			m.Stage, m.StagedAt = *req.Stage, time.Now().Unix()
		}
	})
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "save marks", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) editMark(id string, edit func(*postMark)) error {
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	marks, err := s.marks()
	if err != nil {
		return err
	}
	m := marks[id]
	edit(&m)
	marks[id] = m
	raw, _ := json.Marshal(marks)
	return s.db.SetSetting(settingMarks, string(raw))
}

// handleConfirmPublish notes that an article sent to a platform is out, with
// its address if the person gave one.
func (s *Server) handleConfirmPublish(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.fail(w, http.StatusBadRequest, "invalid request body", err)
		return
	}
	if req.URL = strings.TrimSpace(req.URL); req.URL != "" {
		u, err := url.Parse(req.URL)
		if err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
			s.fail(w, http.StatusBadRequest, "文章链接要以 https:// 或 http:// 开头", nil)
			return
		}
	}
	postID := chi.URLParam(r, "id")
	id, err := strconv.ParseInt(chi.URLParam(r, "record"), 10, 64)
	if err != nil {
		s.fail(w, http.StatusBadRequest, "invalid record", err)
		return
	}
	found, err := s.db.ConfirmPublish(postID, id, req.URL)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "confirm publish", err)
		return
	}
	if !found {
		s.fail(w, http.StatusNotFound, "没有这条发布记录", nil)
		return
	}
	// From here the stage follows from the records again.
	if err := s.editMark(postID, func(m *postMark) { m.Stage, m.StagedAt = "", 0 }); err != nil {
		s.fail(w, http.StatusInternalServerError, "save marks", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type postMeta struct {
	Tags    []string `json:"tags"`
	Cover   string   `json:"cover"`
	Summary string   `json:"summary"`
}

func (s *Server) handleGetMeta(w http.ResponseWriter, r *http.Request) {
	p, err := s.db.GetPost(chi.URLParam(r, "id"))
	if err != nil {
		s.failPostLookup(w, err)
		return
	}
	e, err := s.ws.Load(s.ws.Abs(p.Path))
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "read post file", err)
		return
	}
	m, err := s.metaOf(p, e.Post)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "read article properties", err)
		return
	}
	writeJSON(w, http.StatusOK, m)
}

// handleSaveMeta writes an article's tags, cover and summary into its front
// matter, leaving the body alone. Files opened from outside are not touched.
func (s *Server) handleSaveMeta(w http.ResponseWriter, r *http.Request) {
	var req struct {
		postMeta
		BaseHash string `json:"baseHash"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.fail(w, http.StatusBadRequest, "invalid request body", err)
		return
	}
	p, err := s.db.GetPost(chi.URLParam(r, "id"))
	if err != nil {
		s.failPostLookup(w, err)
		return
	}
	req.Cover, req.Summary = strings.TrimSpace(req.Cover), strings.TrimSpace(req.Summary)
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	path := s.ws.Abs(p.Path)
	cur, err := s.ws.Load(path)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "read post file", err)
		return
	}
	post := cur.Post
	if workspace.IsOutside(p.Path) {
		if !slices.Equal(req.Tags, post.Meta.Tags) {
			s.fail(w, http.StatusForbidden, "从别处打开的文件，front matter 保持原样，不在这里修改标签", nil)
			return
		}
		if err := s.saveOutsideMeta(p, post, req.postMeta); err != nil {
			s.fail(w, http.StatusInternalServerError, "save article properties", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"hash": cur.Hash})
		return
	}
	post.Meta.Tags = nil
	for _, t := range req.Tags {
		if t = strings.TrimSpace(t); t != "" && !slices.Contains(post.Meta.Tags, t) {
			post.Meta.Tags = append(post.Meta.Tags, t)
		}
	}
	post.Meta.Cover = req.Cover
	post.SetSummary(req.Summary)
	post.Meta.Updated = time.Now()
	e, err := s.ws.Save(path, post, req.BaseHash)
	if errors.Is(err, workspace.ErrConflict) || req.BaseHash == "" {
		s.fail(w, http.StatusConflict, "文件在别处被改过了，请重新打开再试", err)
		return
	}
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "save post", err)
		return
	}
	if err := s.ix.IndexFile(e.Path); err != nil {
		s.fail(w, http.StatusInternalServerError, "reindex post", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"hash": e.Hash})
}

// failUser reports an error, in its own words if it is meant for the user.
func (s *Server) failUser(w http.ResponseWriter, what string, err error) {
	if errors.Is(err, workspace.ErrInvalid) {
		s.fail(w, http.StatusBadRequest, err.Error(), err)
		return
	}
	s.fail(w, http.StatusInternalServerError, what, err)
}

// handleMovePost files an article in another folder, or renames its file.
func (s *Server) handleMovePost(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Dir  string `json:"dir"`  // empty to stay in the same folder
		Name string `json:"name"` // empty to keep the file name
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.fail(w, http.StatusBadRequest, "invalid request body", err)
		return
	}
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	p, err := s.db.GetPost(chi.URLParam(r, "id"))
	if err != nil {
		s.failPostLookup(w, err)
		return
	}
	from := s.ws.Abs(p.Path)
	dir, name := filepath.Dir(from), req.Name
	if req.Dir != "" {
		if dir, err = s.ws.Dir(req.Dir); err != nil {
			s.failUser(w, "移动失败", err)
			return
		}
	}
	if name == "" {
		name = filepath.Base(from)
	}
	e, err := s.ws.Load(from)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "read post file", err)
		return
	}
	to, moves, err := s.ws.MovePage(from, dir, name, s.imagesOf(e.Post))
	if err != nil {
		s.failUser(w, "移动失败", err)
		return
	}
	links, err := s.afterMove(moves, to)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "reindex posts", err)
		return
	}
	id := p.ID
	if now, ok := links.IDs[id]; ok {
		id = now
	}
	if p, err = s.db.GetPost(id); err != nil {
		s.fail(w, http.StatusInternalServerError, "reload post", err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		postSummary
		relinked
	}{summarize(*p), links})
}

// imagesOf lists the files an article shows. The rendered page is looked at
// as well, since markdown has more ways to place an image than a pattern
// finds.
func (s *Server) imagesOf(p *workspace.Post) []string {
	out := p.LocalImages()
	res, err := s.renderer.Render(p.Body, render.ProfilePreview, "")
	if err != nil {
		return out
	}
	for _, m := range imgSrcRe.FindAllStringSubmatch(res.HTML, -1) {
		src := html.UnescapeString(m[2])
		if src == "" || isRemoteImage(src) {
			continue
		}
		out = append(out, filepath.FromSlash(src))
		if dec, err := url.PathUnescape(src); err == nil && dec != src {
			out = append(out, filepath.FromSlash(dec))
		}
	}
	return out
}

func (s *Server) handleListFolders(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.ws.EmptyFolders())
}

func (s *Server) handleMakeFolder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Parent, Name string
		Number       bool // with a number, if the name is taken
		Section      bool // at the top level, beside the articles
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.fail(w, http.StatusBadRequest, "invalid request body", err)
		return
	}
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	path, err := s.ws.MakeFolder(req.Parent, req.Name, req.Number)
	if err != nil {
		s.failUser(w, "新建文件夹失败", err)
		return
	}
	if req.Section {
		if err := s.ws.SetSections(append(s.ws.Sections(), filepath.Base(path))); err != nil {
			s.failUser(w, "新建文件夹失败", err)
			return
		}
	}
	writeJSON(w, http.StatusCreated, map[string]string{"path": path})
}

func (s *Server) handleListSections(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.ws.Sections())
}

func (s *Server) handleSetSections(w http.ResponseWriter, r *http.Request) {
	var req struct{ Names []string }
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.fail(w, http.StatusBadRequest, "invalid request body", err)
		return
	}
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	if err := s.ws.SetSections(req.Names); err != nil {
		s.failUser(w, "保存失败", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleRemoveFolder(w http.ResponseWriter, r *http.Request) {
	var req struct{ Path string }
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.fail(w, http.StatusBadRequest, "invalid request body", err)
		return
	}
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	if dir, err := s.ws.Dir(req.Path); err == nil {
		going := []string{dir}
		if dir == s.ws.PostsDir() { // the sections stay
			going, _ = s.ws.Loose()
		}
		s.snapshotUnder(going...)
	}
	t, err := s.ws.TrashFolder(req.Path)
	if err != nil {
		s.failUser(w, "删除文件夹失败", err)
		return
	}
	if err := s.ix.Sync(); err != nil {
		s.fail(w, http.StatusInternalServerError, "reindex posts", err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

// snapshotUnder keeps the text of the articles in files and folders that are
// about to be deleted, as is done for a single one.
func (s *Server) snapshotUnder(going ...string) {
	known, err := s.db.AllPaths()
	if err != nil {
		s.log.Warn("snapshots before delete failed", "err", err)
		return
	}
	for key, p := range known {
		path := s.ws.Abs(key)
		if p.DeletedAt != nil || !slices.ContainsFunc(going, func(dir string) bool {
			rel, err := filepath.Rel(dir, path)
			return err == nil && filepath.IsLocal(rel)
		}) {
			continue
		}
		if e, err := s.ws.Load(path); err == nil {
			if _, err := s.history.Snapshot(p.ID, e.Post.Body, store.KindManual); err != nil {
				s.log.Warn("snapshot before delete failed", "post", p.ID, "err", err)
			}
		}
	}
}

func (s *Server) handleMoveFolder(w http.ResponseWriter, r *http.Request) {
	var req struct{ Path, Parent, Name string }
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.fail(w, http.StatusBadRequest, "invalid request body", err)
		return
	}
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	path, err := s.ws.MoveFolder(req.Path, req.Parent, req.Name)
	if err != nil {
		s.failUser(w, "移动文件夹失败", err)
		return
	}
	moves := []workspace.Moved{{From: filepath.Clean(s.ws.Abs(filepath.FromSlash(req.Path))), To: s.ws.Abs(filepath.FromSlash(path))}}
	links, err := s.afterMove(moves)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "reindex posts", err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Path string `json:"path"`
		relinked
	}{path, links})
}

func (s *Server) handleListTrash(w http.ResponseWriter, r *http.Request) {
	list, err := s.ws.ListTrash()
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "读取回收站失败", err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleReadTrashed(w http.ResponseWriter, r *http.Request) {
	body, err := s.ws.ReadTrashed(chi.URLParam(r, "id"))
	if err != nil {
		s.failUser(w, "读取失败", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"body": body})
}

func (s *Server) handleRestoreTrashed(w http.ResponseWriter, r *http.Request) {
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	path, err := s.ws.Restore(chi.URLParam(r, "id"))
	if err != nil {
		s.failUser(w, "恢复失败", err)
		return
	}
	out := map[string]string{"path": filepath.ToSlash(s.ws.Key(path))}
	if err := s.ix.Sync(); err != nil { // for the others that came with it
		s.fail(w, http.StatusInternalServerError, "文件已放回原处，但读取失败", err)
		return
	}
	if s.ws.Includes(path) {
		if err := s.ix.IndexFile(path); err != nil {
			s.fail(w, http.StatusInternalServerError, "文件已放回原处，但读取失败", err)
			return
		}
		p, err := s.db.GetPostByPath(s.ws.Key(path))
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			s.fail(w, http.StatusInternalServerError, "reload post", err)
			return
		}
		if err == nil {
			out["postId"] = p.ID
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handlePurgeTrashed(w http.ResponseWriter, r *http.Request) {
	if err := s.ws.Purge(chi.URLParam(r, "id")); err != nil {
		s.failUser(w, "删除失败", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// relinked is what became of pages that were moved, and the links to them.
type relinked struct {
	// IDs has the new ID by the old one, of opened files, which go by path.
	IDs       map[string]string `json:"ids,omitempty"`
	Relinked  int               `json:"relinked"`            // pages whose links were updated
	LinksLeft bool              `json:"linksLeft,omitempty"` // some could not be
}

// afterMove brings everything that goes by path up to date: links between
// pages, the order of the tree, what is opened and the index. pages are
// files to index whether or not they look changed.
func (s *Server) afterMove(moves []workspace.Moved, pages ...string) (relinked, error) {
	ids, err := s.ix.Moved(moves)
	if err != nil {
		return relinked{}, err
	}
	if len(ids) > 0 {
		s.idsChanged(ids)
	}
	known, err := s.db.AllPaths()
	if err != nil {
		return relinked{IDs: ids}, err
	}
	for _, path := range pages {
		if err := s.ix.IndexFile(path); err != nil {
			return relinked{IDs: ids}, err
		}
	}
	if err := s.ws.MoveOrder(moves); err != nil {
		s.log.Warn("order of pages not updated", "err", err)
	}
	if err := s.ws.MoveSections(moves); err != nil {
		s.log.Warn("sections not updated", "err", err)
	}
	// The files are where they were asked to be, so what goes wrong with a
	// link is reported but does not make the move a failure.
	changed, err := s.ws.Relink(moves...)
	links := relinked{IDs: ids, Relinked: len(changed), LinksLeft: err != nil}
	if err != nil {
		s.log.Warn("links not updated", "err", err)
	}
	if err := s.ix.Sync(); err != nil {
		return links, err
	}

	hidden := map[string]bool{}
	for _, p := range known {
		hidden[p.ID] = p.Hidden
	}
	now, err := s.db.AllPaths()
	if err != nil {
		return links, err
	}
	// With another path or content, what was taken off the list would count
	// as new.
	for _, p := range now {
		if hidden[p.ID] && !p.Hidden {
			if err := s.db.HidePost(p.ID); err != nil {
				s.log.Warn("hide moved post failed", "post", p.ID, "err", err)
			}
			_ = s.db.RemoveFromSearch(p.ID)
		}
	}
	var edited []string
	for _, path := range changed {
		if p, ok := now[s.ws.Key(path)]; ok {
			edited = append(edited, p.ID)
		}
	}
	s.publishEdited(edited)
	return links, nil
}

// idsChanged carries what is kept by ID over to new ones, and tells the
// pages that have one of the articles open. The caller holds fileMu.
func (s *Server) idsChanged(ids map[string]string) {
	marks, err := s.marks()
	if err != nil {
		s.log.Warn("marks not carried over", "err", err)
	}
	carried := false
	for from, to := range ids {
		m, ok := marks[from]
		if _, stale := marks[to]; ok || stale { // stale: of a file that used to be there
			delete(marks, from)
			delete(marks, to)
			carried = true
		}
		if ok {
			marks[to] = m
		}
		if title, ok := s.oldTitles[from]; ok {
			delete(s.oldTitles, from)
			s.oldTitles[to] = title
		}
	}
	if carried {
		raw, _ := json.Marshal(marks)
		if err := s.db.SetSetting(settingMarks, string(raw)); err != nil {
			s.log.Warn("marks not carried over", "err", err)
		}
	}
	if err := s.moveOutsideMeta(ids); err != nil {
		s.log.Warn("covers and summaries not carried over", "err", err)
	}
	s.Publish("file", map[string]any{"kind": "moved", "ids": ids})
}

func (s *Server) handleGetOrder(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.ws.Order())
}

// handleSetOrder records the order the user dragged a folder's items into.
func (s *Server) handleSetOrder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Dir   string   `json:"dir"`
		Names []string `json:"names"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.fail(w, http.StatusBadRequest, "invalid request body", err)
		return
	}
	if err := s.ws.SetOrder(req.Dir, req.Names); err != nil {
		s.failUser(w, "保存顺序失败", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
