package alist

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"strings"
	"sync"
	"testing"

	"github.com/charmbracelet/log"
	storconfig "github.com/krau/SaveAny-Bot/config/storage"
)

// fakeAlist answers the fs endpoints a save touches: put, get, mkdir, rename
// and remove. Rename refuses to replace an existing name the way the real
// non-overwriting rename does.
type fakeAlist struct {
	mu    sync.Mutex
	files map[string]string
}

func (f *fakeAlist) writeJSON(w http.ResponseWriter, code int, message string, data any) {
	payload := map[string]any{"code": code, "message": message}
	if data != nil {
		payload["data"] = data
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		w.WriteHeader(http.StatusInternalServerError)
	}
}

// hasChildren reports whether any recorded file lives under dirPath, which is
// how this fake models a directory.
func (f *fakeAlist) hasChildren(dirPath string) bool {
	prefix := strings.TrimSuffix(dirPath, "/") + "/"
	for candidate := range f.files {
		if strings.HasPrefix(candidate, prefix) {
			return true
		}
	}
	return false
}

func (f *fakeAlist) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/me":
			f.writeJSON(w, http.StatusOK, "ok", map[string]any{"id": 1, "username": "tester"})
		case r.URL.Path == "/api/fs/get":
			var body struct {
				Path string `json:"path"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.mu.Lock()
			content, ok := f.files[body.Path]
			isDir := f.hasChildren(body.Path)
			f.mu.Unlock()
			if !ok && !isDir {
				f.writeJSON(w, http.StatusNotFound, "not found", nil)
				return
			}
			if isDir {
				f.writeJSON(w, http.StatusOK, "ok", map[string]any{"name": body.Path, "is_dir": true})
				return
			}
			f.writeJSON(w, http.StatusOK, "ok", map[string]any{"name": body.Path, "size": len(content)})
		case r.URL.Path == "/api/fs/mkdir":
			f.writeJSON(w, http.StatusOK, "ok", nil)
		case r.URL.Path == "/api/fs/put":
			path, err := url.PathUnescape(r.Header.Get("File-Path"))
			if err != nil {
				f.writeJSON(w, http.StatusBadRequest, "bad path", nil)
				return
			}
			content, err := io.ReadAll(r.Body)
			if err != nil {
				f.writeJSON(w, http.StatusInternalServerError, "read failed", nil)
				return
			}
			f.mu.Lock()
			f.files[path] = string(content)
			f.mu.Unlock()
			f.writeJSON(w, http.StatusOK, "ok", nil)
		case r.URL.Path == "/api/fs/rename":
			var body fsRenameRequest
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				f.writeJSON(w, http.StatusBadRequest, "bad body", nil)
				return
			}
			from := body.Path
			to := strings.TrimSuffix(path.Dir(from), "/") + "/" + body.Name
			f.mu.Lock()
			defer f.mu.Unlock()
			content, ok := f.files[from]
			if !ok {
				f.writeJSON(w, http.StatusNotFound, "staged file missing", nil)
				return
			}
			if _, exists := f.files[to]; exists && !body.Overwrite {
				f.writeJSON(w, http.StatusConflict, "file exists", nil)
				return
			}
			f.files[to] = content
			delete(f.files, from)
			f.writeJSON(w, http.StatusOK, "ok", nil)
		case r.URL.Path == "/api/fs/copy", r.URL.Path == "/api/fs/move":
			var body fsCopyMoveRequest
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				f.writeJSON(w, http.StatusBadRequest, "bad body", nil)
				return
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			for _, name := range body.Names {
				from := strings.TrimSuffix(body.SrcDir, "/") + "/" + name
				to := strings.TrimSuffix(body.DstDir, "/") + "/" + name
				content, ok := f.files[from]
				if !ok {
					f.writeJSON(w, http.StatusInternalServerError, "object not found", nil)
					return
				}
				if _, exists := f.files[to]; exists && !body.Overwrite {
					f.writeJSON(w, http.StatusInternalServerError, "file exists", nil)
					return
				}
				f.files[to] = content
				if r.URL.Path == "/api/fs/move" && from != to {
					delete(f.files, from)
				}
			}
			f.writeJSON(w, http.StatusOK, "ok", nil)
		case r.URL.Path == "/api/fs/remove":
			var body fsRemoveRequest
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				f.writeJSON(w, http.StatusBadRequest, "bad body", nil)
				return
			}
			f.mu.Lock()
			for _, name := range body.Names {
				delete(f.files, strings.TrimSuffix(body.Dir, "/")+"/"+name)
			}
			f.mu.Unlock()
			f.writeJSON(w, http.StatusOK, "ok", nil)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

func newFakeAlistStorage(t *testing.T) (*Alist, *fakeAlist) {
	t.Helper()
	fake := &fakeAlist{files: make(map[string]string)}
	server := httptest.NewServer(fake.handler())
	t.Cleanup(server.Close)
	st := &Alist{logger: log.New(io.Discard)}
	if err := st.Init(context.Background(), &storconfig.AlistStorageConfig{
		BaseConfig: storconfig.BaseConfig{ID: 1, Name: "alist", Type: "alist"},
		URL:        server.URL,
		BasePath:   "/data",
		Token:      "token",
	}); err != nil {
		t.Fatalf("init: %v", err)
	}
	return st, fake
}

func TestSaveWithPathPublishesOnlyFreeNames(t *testing.T) {
	st, fake := newFakeAlistStorage(t)
	fake.files["/data/album/photo.jpg"] = "first"

	stored, err := st.SaveWithPath(context.Background(), strings.NewReader("second"), "album/photo.jpg")
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if stored != "album/photo_1.jpg" {
		t.Fatalf("stored path = %q, want album/photo_1.jpg", stored)
	}
	if fake.files["/data/album/photo.jpg"] != "first" {
		t.Fatal("existing file was replaced")
	}
	if fake.files["/data/album/photo_1.jpg"] != "second" {
		t.Fatalf("published content = %q", fake.files["/data/album/photo_1.jpg"])
	}
	for path := range fake.files {
		if strings.Contains(path, ".part-") {
			t.Fatalf("staging file left behind: %s", path)
		}
	}
}

func TestConcurrentSavesNeverOverwrite(t *testing.T) {
	st, fake := newFakeAlistStorage(t)
	const saves = 4
	var wg sync.WaitGroup
	paths := make([]string, saves)
	errs := make([]error, saves)
	for i := 0; i < saves; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			paths[i], errs[i] = st.SaveWithPath(context.Background(), strings.NewReader(fmt.Sprintf("content-%d", i)), "album/photo.jpg")
		}(i)
	}
	wg.Wait()

	seen := make(map[string]bool, saves)
	for i, err := range errs {
		if err != nil {
			t.Fatalf("save %d: %v", i, err)
		}
		if seen[paths[i]] {
			t.Fatalf("two saves published the same path %q", paths[i])
		}
		seen[paths[i]] = true
		if got := fake.files["/data/"+paths[i]]; got != fmt.Sprintf("content-%d", i) {
			t.Fatalf("path %q holds %q, want content-%d", paths[i], got, i)
		}
	}
}
