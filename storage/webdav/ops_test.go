package webdav

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/krau/SaveAny-Bot/pkg/storagetypes"
)

func saveWebdavFile(t *testing.T, st *Webdav, storagePath, content string) {
	t.Helper()
	if err := st.Save(context.Background(), strings.NewReader(content), storagePath); err != nil {
		t.Fatalf("save %s: %v", storagePath, err)
	}
}

func TestWebdavStatReportsAFile(t *testing.T) {
	st, _ := newMemWebdav(t)
	saveWebdavFile(t, st, "docs/report.txt", "hello")

	info, err := st.Stat(context.Background(), "docs/report.txt")
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.IsDir || info.Size != 5 {
		t.Fatalf("stat = %+v, want a 5 byte file", info)
	}
	if info.Path != "media/docs/report.txt" && info.Path != "docs/report.txt" {
		t.Fatalf("stat path = %q, want a media-relative path", info.Path)
	}
}

func TestWebdavStatReportsMissingPaths(t *testing.T) {
	st, _ := newMemWebdav(t)
	if _, err := st.Stat(context.Background(), "missing.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat error = %v, want ErrNotExist", err)
	}
}

func TestWebdavDeleteRemovesAFile(t *testing.T) {
	st, _ := newMemWebdav(t)
	saveWebdavFile(t, st, "gone.txt", "bytes")

	if err := st.Delete(context.Background(), "gone.txt"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	exists, err := st.Exists(context.Background(), "gone.txt")
	if err != nil {
		t.Fatalf("exists: %v", err)
	}
	if exists {
		t.Fatal("the file still exists after delete")
	}
}

// A collection DELETE is recursive in WebDAV, so the storage must refuse it
// before the request is sent.
func TestWebdavDeleteRefusesCollections(t *testing.T) {
	st, _ := newMemWebdav(t)
	saveWebdavFile(t, st, "album/one.txt", "1")
	saveWebdavFile(t, st, "album/two.txt", "2")

	err := st.Delete(context.Background(), "album")
	if !errors.Is(err, storagetypes.ErrDirectory) {
		t.Fatalf("delete collection error = %v, want ErrDirectory", err)
	}
	for _, name := range []string{"album/one.txt", "album/two.txt"} {
		exists, err := st.Exists(context.Background(), name)
		if err != nil {
			t.Fatalf("exists %s: %v", name, err)
		}
		if !exists {
			t.Fatalf("%s was removed by a refused collection delete", name)
		}
	}
}

func TestWebdavCopyRefusesAnExistingTarget(t *testing.T) {
	st, _ := newMemWebdav(t)
	saveWebdavFile(t, st, "source.txt", "mine")
	saveWebdavFile(t, st, "target.txt", "theirs")

	_, err := st.Copy(context.Background(), "source.txt", "target.txt", false)
	if !errors.Is(err, storagetypes.ErrAlreadyExists) {
		t.Fatalf("copy error = %v, want ErrAlreadyExists", err)
	}
}

func TestWebdavCopyAndMoveFollowTheOverwriteRule(t *testing.T) {
	st, _ := newMemWebdav(t)
	saveWebdavFile(t, st, "source.txt", "mine")
	saveWebdavFile(t, st, "target.txt", "theirs")

	stored, err := st.Copy(context.Background(), "source.txt", "target.txt", true)
	if err != nil {
		t.Fatalf("copy: %v", err)
	}
	if stored == "" {
		t.Fatal("copy returned an empty path")
	}
	content, err := readWebdav(t, st, "target.txt")
	if err != nil {
		t.Fatalf("read target: %v", err)
	}
	if content != "mine" {
		t.Fatalf("target content = %q, want mine", content)
	}

	moved, err := st.Move(context.Background(), "target.txt", "moved.txt", false)
	if err != nil {
		t.Fatalf("move: %v", err)
	}
	if moved == "" {
		t.Fatal("move returned an empty path")
	}
	exists, err := st.Exists(context.Background(), "target.txt")
	if err != nil {
		t.Fatalf("exists: %v", err)
	}
	if exists {
		t.Fatal("the source still exists after a move")
	}
	content, err = readWebdav(t, st, "moved.txt")
	if err != nil {
		t.Fatalf("read moved: %v", err)
	}
	if content != "mine" {
		t.Fatalf("moved content = %q, want mine", content)
	}
}

func readWebdav(t *testing.T, st *Webdav, storagePath string) (string, error) {
	t.Helper()
	reader, _, err := st.OpenFile(context.Background(), storagePath)
	if err != nil {
		return "", err
	}
	defer reader.Close()
	content, err := io.ReadAll(reader)
	if err != nil {
		return "", err
	}
	return string(content), nil
}
