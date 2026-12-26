package server

import (
	"github.com/corollad/cowrite/internal/workspace"
)

// A title changes with every pause in typing it. Links that show it are
// updated only once the user turns to another article, rather than writing
// other files over and over with half a title.

// titleChanged notes that links may still show an article's old title. The
// caller holds fileMu, as for everything about oldTitles.
func (s *Server) titleChanged(id, from, to string) {
	if from == to || from == "" || from == workspace.NoTitle {
		return
	}
	if _, ok := s.oldTitles[id]; ok {
		return // links show the one from before
	}
	if s.oldTitles == nil {
		s.oldTitles = map[string]string{}
	}
	s.oldTitles[id] = from
}

// updateLinkTitles makes links show the present titles of the articles they
// lead to, leaving out the one that is being written.
func (s *Server) updateLinkTitles(writing string) {
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	var ids []string
	for id, from := range s.oldTitles {
		if id == writing {
			continue
		}
		p, err := s.db.GetPost(id)
		if err != nil {
			delete(s.oldTitles, id) // gone
			continue
		}
		if p.Title == workspace.NoTitle {
			continue // emptied, perhaps to be written anew
		}
		delete(s.oldTitles, id)
		if p.Title == from {
			continue
		}
		linking, err := s.db.Backlinks(p.Path)
		if err != nil {
			s.log.Warn("link titles not updated", "post", id, "err", err)
			continue
		}
		for _, l := range linking {
			if workspace.IsOutside(l.Path) {
				continue // not ours to edit unasked
			}
			path := s.ws.Abs(l.Path)
			changed, err := s.ws.Retitle(path, s.ws.Abs(p.Path), from, p.Title)
			if err == nil && changed {
				ids = append(ids, l.ID)
				err = s.ix.IndexFile(path)
			}
			if err != nil {
				s.log.Warn("link title not updated", "path", l.Path, "err", err)
			}
		}
	}
	s.publishEdited(ids)
}

// publishEdited tells whoever has one of the articles open to load it
// again. In one event: many would overrun a browser's queue.
func (s *Server) publishEdited(ids []string) {
	if len(ids) > 0 {
		s.Publish("file", map[string]any{"kind": "updated", "postIds": ids})
	}
}
