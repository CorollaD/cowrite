package server

import (
	"bytes"
	"io/fs"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMaterialLibrary(t *testing.T) {
	e := newTestEnv(t)

	// Built-in presets are all embedded and readable as real images.
	list := decode[[]materialInfo](t, e.do("GET", "/api/materials", nil, nil))
	files, err := fs.Glob(builtinMaterials, "materials/*.jpg")
	if err != nil || len(files) == 0 || len(list) != len(files) {
		t.Fatalf("%d materials for %d embedded files (%v)", len(list), len(files), err)
	}
	for _, m := range list {
		if !m.Builtin || m.Group == "" || m.Name == "" || !strings.HasPrefix(m.URL, "/api/materials/") {
			t.Errorf("bad preset: %+v", m)
		}
		rec := e.do("GET", m.URL, nil, nil)
		if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "image/") {
			t.Errorf("GET %s: %d %q", m.URL, rec.Code, rec.Header().Get("Content-Type"))
		}
	}

	// Built-in materials cannot be deleted.
	if rec := e.do("DELETE", list[0].URL, nil, nil); rec.Code != http.StatusBadRequest {
		t.Errorf("delete builtin: %d %s", rec.Code, rec.Body)
	}

	// Applying a preset material as a post's cover copies it beside the post.
	e.write("posts/a.md", "# 封面测试\n\n正文。\n")
	e.sync()
	id := e.items()["封面测试"].ID
	rec := e.do("POST", "/api/posts/"+id+"/cover/material", map[string]string{"id": list[0].ID}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("use preset cover: %d %s", rec.Code, rec.Body)
	}
	used := decode[map[string]string](t, rec)
	if !strings.HasPrefix(used["path"], "images/") {
		t.Errorf("cover path = %q, want images/...", used["path"])
	}
	if rec := e.do("GET", "/api/posts/"+id+"/files/"+used["path"], nil, nil); rec.Code != http.StatusOK {
		t.Errorf("copied cover unreadable: %d", rec.Code)
	}

	// Uploading a custom material adds it under 我的素材 and lets it be used & deleted.
	img := picture(t, 24)
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("image", "自定义封面.png")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write(img)
	_ = mw.Close()
	req := httptest.NewRequest("POST", "http://127.0.0.1:8080/api/materials", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	up := httptest.NewRecorder()
	e.h.ServeHTTP(up, req)
	if up.Code != http.StatusCreated {
		t.Fatalf("upload material: %d %s", up.Code, up.Body)
	}
	custom := decode[materialInfo](t, up)
	if custom.Builtin || custom.Group != "我的素材" || custom.Name != "自定义封面" {
		t.Errorf("uploaded = %+v", custom)
	}
	if rec := e.do("GET", custom.URL, nil, nil); rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), img) {
		t.Errorf("GET custom: %d, %d bytes", rec.Code, rec.Body.Len())
	}
	if rec := e.do("POST", "/api/posts/"+id+"/cover/material", map[string]string{"id": custom.ID}, nil); rec.Code != http.StatusCreated {
		t.Errorf("use custom cover: %d %s", rec.Code, rec.Body)
	}
	e.must(http.StatusNoContent, "DELETE", custom.URL, nil)
	if rec := e.do("GET", custom.URL, nil, nil); rec.Code != http.StatusNotFound {
		t.Errorf("deleted custom still served: %d", rec.Code)
	}
}
