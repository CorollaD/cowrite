package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/corollad/cowrite/internal/ai"
	"github.com/corollad/cowrite/internal/publish/wechat"
	"github.com/corollad/cowrite/internal/store"
)

const (
	// maxFigures is how many images one article can have arranged.
	maxFigures = 60
	// maxPictures is how many of them the model is shown, and pictureSize
	// how large: enough to read a screenshot by, at a bearable cost.
	maxPictures = 16
	pictureSize = 1024
)

type arrangeRequest struct {
	PostID  string `json:"postId"`
	Article string `json:"article"` // its blocks of text, numbered from 1
	Blocks  int    `json:"blocks"`  // how many there are
	Images  []struct {
		Src string `json:"src"` // as in the article
		Alt string `json:"alt"`
		Now int    `json:"now"`
	} `json:"images"`
	Look bool   `json:"look"` // the model may see the images
	Lang string `json:"lang"`
}

type arrangeResponse struct {
	Places []ai.Place `json:"places"`
	// Seen are the images the model was shown, none if it takes no images.
	Seen []int `json:"seen"`
}

// handleArrange asks the writing model where the images of an article
// belong. Moving them is up to the page.
func (s *Server) handleArrange(w http.ResponseWriter, r *http.Request) {
	var req arrangeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Images) == 0 || req.Blocks < 1 {
		s.fail(w, http.StatusBadRequest, "invalid request body", err)
		return
	}
	if len(req.Images) > maxFigures {
		s.fail(w, http.StatusBadRequest, fmt.Sprintf("图片太多，一次最多编排 %d 张", maxFigures), nil)
		return
	}
	p, err := s.db.GetPost(req.PostID)
	if err != nil {
		s.fail(w, http.StatusNotFound, "post not found", err)
		return
	}
	cfg, err := s.currentConfig()
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "read ai config", err)
		return
	}
	if cfg.BaseURL == "" || cfg.Model == "" {
		s.fail(w, http.StatusBadRequest, "AI 尚未配置，请先在设置里选择模型", nil)
		return
	}
	key, err := s.secrets.Get(chatSecret(cfg.ProviderID, cfg.BaseURL))
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "read api key", err)
		return
	}

	figures := make([]ai.Figure, len(req.Images))
	for i, img := range req.Images {
		figures[i] = ai.Figure{Alt: img.Alt, Name: imageName(img.Src), Now: img.Now}
	}
	var pictures []ai.Picture
	out := arrangeResponse{Seen: []int{}}
	if req.Look {
		pictures, out.Seen = s.picturesFor(p, req)
	}

	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	client := ai.NewClient(cfg.BaseURL, key)
	ask := func() (string, error) {
		seen := map[int]bool{}
		for _, n := range out.Seen {
			seen[n] = true
		}
		return complete(ctx, client, ai.Request{
			System: ai.ArrangeSystem, Model: cfg.Model, Temperature: 0.2, NoThinking: true,
			Prompt:   ai.BuildArrangePrompt(req.Article, figures, seen, req.Lang),
			Pictures: pictures,
		})
	}
	answer, err := ask()
	if err != nil && len(pictures) > 0 && ctx.Err() == nil {
		// Providers refuse images in many ways, so any failure may be that.
		s.log.Info("arranging images without showing them", "err", err)
		pictures, out.Seen = nil, []int{}
		answer, err = ask()
	}
	if ctx.Err() != nil && r.Context().Err() == nil {
		s.fail(w, http.StatusGatewayTimeout, "模型太久没有回答，换一个快一点的模型再试", ctx.Err())
		return
	}
	if err != nil {
		s.fail(w, http.StatusBadGateway, err.Error(), err)
		return
	}
	if out.Places, err = ai.ParsePlaces(answer, len(figures), req.Blocks); err != nil {
		s.fail(w, http.StatusBadGateway, "模型没有按要求回答，再试一次或换一个模型", err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// picturesFor reads the article's own images, and says which those are.
// Images from the web are not fetched.
func (s *Server) picturesFor(p *store.Post, req arrangeRequest) (pictures []ai.Picture, seen []int) {
	seen = []int{}
	dir, root := filepath.Dir(s.ws.Abs(p.Path)), s.imageRoot(p)
	for i, img := range req.Images {
		if len(pictures) == maxPictures {
			break
		}
		data, _, ok := readLocalImageIn(img.Src, dir, root)
		if !ok {
			continue
		}
		small, err := wechat.Shrink(data, pictureSize)
		if err != nil {
			continue // an SVG, say
		}
		pictures = append(pictures, ai.Picture{Label: ai.FigureLabel(i + 1), JPEG: small})
		seen = append(seen, i+1)
	}
	return pictures, seen
}

func imageName(src string) string {
	if strings.HasPrefix(src, "data:") {
		return "-"
	}
	src, _, _ = strings.Cut(src, "?")
	if dec, err := url.PathUnescape(src); err == nil {
		src = dec
	}
	return path.Base(filepath.ToSlash(src))
}

// complete returns a whole answer at once.
func complete(ctx context.Context, client *ai.Client, req ai.Request) (string, error) {
	deltas, err := client.Stream(ctx, req)
	if err != nil {
		return "", err
	}
	var text strings.Builder
	for d := range deltas {
		if d.Err != nil {
			return "", d.Err
		}
		text.WriteString(d.Text)
	}
	return text.String(), ctx.Err()
}
