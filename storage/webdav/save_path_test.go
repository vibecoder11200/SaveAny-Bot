package webdav

import (
	"context"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/charmbracelet/log"
	storconfig "github.com/krau/SaveAny-Bot/config/storage"
	"golang.org/x/net/webdav"
)

func newMemWebdav(t *testing.T) (*Webdav, webdav.FileSystem) {
	t.Helper()
	fs := webdav.NewMemFS()
	server := httptest.NewServer(&webdav.Handler{Prefix: "/dav", FileSystem: fs, LockSystem: webdav.NewMemLS()})
	t.Cleanup(server.Close)
	st := &Webdav{logger: log.New(io.Discard)}
	if err := st.Init(context.Background(), &storconfig.WebdavStorageConfig{
		BaseConfig: storconfig.BaseConfig{ID: 1, Name: "dav", Type: "webdav"},
		URL:        server.URL + "/dav",
		BasePath:   "/media",
		Username:   "user",
		Password:   "pass",
	}); err != nil {
		t.Fatalf("init: %v", err)
	}
	return st, fs
}

func readMemFile(t *testing.T, fs webdav.FileSystem, path string) string {
	t.Helper()
	f, err := fs.OpenFile(context.Background(), path, 0, 0)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer f.Close()
	content, err := io.ReadAll(f)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(content)
}

func TestSaveWithPathReportsTheWrittenPath(t *testing.T) {
	st, fs := newMemWebdav(t)
	ctx := context.Background()

	stored, err := st.SaveWithPath(ctx, stringReader("first"), "album/photo.jpg")
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if stored != "album/photo.jpg" {
		t.Fatalf("first save reported %q", stored)
	}
	stored, err = st.SaveWithPath(ctx, stringReader("second"), "album/photo.jpg")
	if err != nil {
		t.Fatalf("second save: %v", err)
	}
	if stored != "album/photo_1.jpg" {
		t.Fatalf("colliding save reported %q, want album/photo_1.jpg", stored)
	}
	if got := readMemFile(t, fs, "/media/album/photo.jpg"); got != "first" {
		t.Fatalf("original content = %q, want first", got)
	}
	if got := readMemFile(t, fs, "/media/album/photo_1.jpg"); got != "second" {
		t.Fatalf("conflict content = %q, want second", got)
	}
}

func stringReader(s string) io.Reader {
	return io.LimitReader(strings.NewReader(s), int64(len(s)))
}
