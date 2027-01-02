package alist

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/charmbracelet/log"
	storconfig "github.com/krau/SaveAny-Bot/config/storage"
	"github.com/krau/SaveAny-Bot/pkg/storagetypes"
)

func newOpsAlist(t *testing.T) (*Alist, *fakeAlist) {
	t.Helper()
	fake := &fakeAlist{files: map[string]string{"/data/album/one.jpg": "first", "/data/album/two.jpg": "second"}}
	server := httptest.NewServer(fake.handler())
	t.Cleanup(server.Close)
	st := &Alist{logger: log.New(io.Discard)}
	if err := st.Init(t.Context(), &storconfig.AlistStorageConfig{
		BaseConfig: storconfig.BaseConfig{ID: 1, Name: "alist", Type: "alist"},
		URL:        server.URL,
		BasePath:   "/data",
		Token:      "token",
	}); err != nil {
		t.Fatalf("init: %v", err)
	}
	return st, fake
}

func TestAlistStatReportsAFile(t *testing.T) {
	st, _ := newOpsAlist(t)
	info, err := st.Stat(context.Background(), "album/one.jpg")
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Size != 5 || info.IsDir || info.Path != "album/one.jpg" {
		t.Fatalf("stat = %+v, want a 5 byte file at album/one.jpg", info)
	}
}

func TestAlistStatReportsMissingPaths(t *testing.T) {
	st, _ := newOpsAlist(t)
	if _, err := st.Stat(context.Background(), "album/missing.jpg"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat error = %v, want ErrNotExist", err)
	}
}

func TestAlistDeleteRemovesTheFile(t *testing.T) {
	st, fake := newOpsAlist(t)
	if err := st.Delete(context.Background(), "album/one.jpg"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, exists := fake.files["/data/album/one.jpg"]; exists {
		t.Fatal("the file still exists after delete")
	}
	if _, exists := fake.files["/data/album/two.jpg"]; !exists {
		t.Fatal("delete removed a sibling")
	}
}

func TestAlistDeleteRefusesDirectories(t *testing.T) {
	st, fake := newOpsAlist(t)
	if err := st.Delete(context.Background(), "album"); !errors.Is(err, storagetypes.ErrDirectory) {
		t.Fatalf("delete directory error = %v, want ErrDirectory", err)
	}
	if len(fake.files) != 2 {
		t.Fatalf("%d files left, want the album untouched", len(fake.files))
	}
}

func TestAlistCopyRefusesAnExistingTarget(t *testing.T) {
	st, fake := newOpsAlist(t)
	fake.files["/data/target.jpg"] = "theirs"

	if _, err := st.Copy(context.Background(), "album/one.jpg", "target.jpg", false); !errors.Is(err, storagetypes.ErrAlreadyExists) {
		t.Fatalf("copy error = %v, want ErrAlreadyExists", err)
	}
	if got := fake.files["/data/target.jpg"]; got != "theirs" {
		t.Fatalf("target = %q, want theirs", got)
	}
}

func TestAlistCopyRenamesToTheRequestedName(t *testing.T) {
	st, fake := newOpsAlist(t)
	stored, err := st.Copy(context.Background(), "album/one.jpg", "copied/first.jpg", false)
	if err != nil {
		t.Fatalf("copy: %v", err)
	}
	if stored != "copied/first.jpg" {
		t.Fatalf("stored path = %q, want copied/first.jpg", stored)
	}
	if got := fake.files["/data/copied/first.jpg"]; got != "first" {
		t.Fatalf("copied content = %q, want first", got)
	}
	if _, exists := fake.files["/data/album/one.jpg"]; !exists {
		t.Fatal("a copy removed its source")
	}
}

func TestAlistCopyOverwritesWhenAsked(t *testing.T) {
	st, fake := newOpsAlist(t)
	fake.files["/data/target.jpg"] = "theirs"
	if _, err := st.Copy(context.Background(), "album/one.jpg", "target.jpg", true); err != nil {
		t.Fatalf("copy: %v", err)
	}
	if got := fake.files["/data/target.jpg"]; got != "first" {
		t.Fatalf("target = %q, want first", got)
	}
}

func TestAlistMoveRemovesTheSource(t *testing.T) {
	st, fake := newOpsAlist(t)
	if _, err := st.Move(context.Background(), "album/two.jpg", "moved/two.jpg", false); err != nil {
		t.Fatalf("move: %v", err)
	}
	if got := fake.files["/data/moved/two.jpg"]; got != "second" {
		t.Fatalf("moved content = %q, want second", got)
	}
	if _, exists := fake.files["/data/album/two.jpg"]; exists {
		t.Fatal("the source still exists after a move")
	}
}

func TestAlistOperationsRejectTraversal(t *testing.T) {
	st, _ := newOpsAlist(t)
	ctx := context.Background()
	if _, err := st.Stat(ctx, "../escape"); !errors.Is(err, storagetypes.ErrPathEscape) {
		t.Fatalf("stat error = %v, want ErrPathEscape", err)
	}
	if _, err := st.Copy(ctx, "album/one.jpg", "../escape.jpg", false); !errors.Is(err, storagetypes.ErrPathEscape) {
		t.Fatalf("copy error = %v, want ErrPathEscape", err)
	}
	if err := st.Delete(ctx, "../escape"); !errors.Is(err, storagetypes.ErrPathEscape) {
		t.Fatalf("delete error = %v, want ErrPathEscape", err)
	}
}
