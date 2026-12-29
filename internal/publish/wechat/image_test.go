package wechat

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/corollad/cowrite/internal/publish"
)

// noisy is a picture that compresses badly, half of it transparent.
func noisy(w, h int) *image.NRGBA {
	r := rand.New(rand.NewPCG(1, 2))
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w / 2 {
			img.SetNRGBA(x, y, color.NRGBA{uint8(r.Uint32()), uint8(r.Uint32()), uint8(r.Uint32()), 255})
		}
	}
	return img
}

func asPNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestFitImage(t *testing.T) {
	small := asPNG(t, noisy(20, 20))
	if got, ct, err := fitImage(small, maxBodyImage); err != nil || ct != "image/png" || !bytes.Equal(got, small) {
		t.Errorf("a small PNG was changed: %s, %v", ct, err)
	}

	big := asPNG(t, noisy(1000, 850))
	if len(big) < maxBodyImage {
		t.Fatalf("the test image has only %d bytes", len(big))
	}
	got, ct, err := fitImage(big, maxBodyImage)
	if err != nil || ct != "image/jpeg" || len(got) >= maxBodyImage {
		t.Fatalf("big PNG: %d bytes, %s, %v", len(got), ct, err)
	}
	img, err := jpeg.Decode(bytes.NewReader(got))
	if err != nil {
		t.Fatal(err)
	}
	b := img.Bounds()
	if r, _, _, _ := img.At(b.Max.X-5, b.Max.Y/2).RGBA(); r>>8 < 250 {
		t.Errorf("what was transparent is not white: %d", r>>8)
	}

	for name, data := range map[string][]byte{"svg": []byte("<svg/>"), "empty": nil, "cut off": big[:len(big)/2]} {
		if _, _, err := fitImage(data, 10); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// Photos from phones are stored sideways with a note on how to turn them.
func TestFitImageKeepsPhotosUpright(t *testing.T) {
	// Red on the left; turned clockwise, as 6 asks, that is the top.
	img := image.NewRGBA(image.Rect(0, 0, 80, 40))
	for y := range 40 {
		for x := range 80 {
			c := color.RGBA{0, 0, 255, 255}
			if x < 40 {
				c = color.RGBA{255, 0, 0, 255}
			}
			img.SetRGBA(x, y, c)
		}
	}
	var plain bytes.Buffer
	if err := jpeg.Encode(&plain, img, &jpeg.Options{Quality: 100}); err != nil {
		t.Fatal(err)
	}
	exif := "Exif\x00\x00MM\x00\x2a\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01\x00\x06\x00\x00\x00\x00\x00\x00"
	photo := append([]byte{0xFF, 0xD8, 0xFF, 0xE1, 0, byte(len(exif) + 2)}, exif...)
	photo = append(photo, plain.Bytes()[2:]...)
	photo = append(photo, make([]byte, 20_000)...) // over the limit below

	got, _, err := fitImage(photo, 20_000)
	if err != nil {
		t.Fatal(err)
	}
	out, err := jpeg.Decode(bytes.NewReader(got))
	if err != nil {
		t.Fatal(err)
	}
	if s := out.Bounds().Size(); s != image.Pt(40, 80) {
		t.Fatalf("size = %v, want 40x80", s)
	}
	if r, _, b, _ := out.At(20, 10).RGBA(); r < b {
		t.Error("the photo was turned the wrong way")
	}
}

// Images over the limits reach WeChat converted, not refused.
func TestPublishFitsImages(t *testing.T) {
	sizes := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/token"):
			fmt.Fprint(w, `{"access_token":"t","expires_in":7200}`)
		case strings.HasSuffix(r.URL.Path, "/draft/add"):
			fmt.Fprint(w, `{"media_id":"d"}`)
		default:
			f, h, err := r.FormFile("media")
			if err != nil {
				t.Error(err)
				return
			}
			data, _ := io.ReadAll(f)
			sizes[h.Filename+" "+h.Header.Get("Content-Type")] = len(data)
			_ = json.NewEncoder(w).Encode(map[string]string{"url": "https://mmbiz/1", "media_id": "m"})
		}
	}))
	defer srv.Close()
	c := New("a", "b", newMemStore())
	c.BaseURL = srv.URL
	big := asPNG(t, noisy(1000, 850))
	article := publish.Article{
		Title: "t", HTML: `<img src="a.png"/>`, Cover: big, CoverCT: "image/png",
		Images: []publish.Image{{SrcURL: "a.png", Data: big, CT: "image/png"}},
	}
	if _, err := NewPublisher(c, "").Publish(context.Background(), article); err != nil {
		t.Fatal(err)
	}
	if n := sizes["image-0.jpg image/jpeg"]; n == 0 || n >= maxBodyImage {
		t.Errorf("uploaded: %v", sizes)
	}
	if sizes["cover.png image/png"] != len(big) {
		t.Errorf("a cover within its limit was changed: %v", sizes)
	}

	article.Images[0].Data = []byte("<svg/>")
	if _, err := NewPublisher(c, "").Publish(context.Background(), article); err == nil || !strings.Contains(err.Error(), "a.png") {
		t.Errorf("error does not name the image: %v", err)
	}
}
