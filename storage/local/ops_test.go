package local

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/krau/SaveAny-Bot/pkg/storagetypes"
)

func writeFile(t *testing.T, st *Local, storagePath, content string) {
	t.Helper()
	if err := st.Save(context.Background(), strings.NewReader(content), storagePath); err != nil {
		t.Fatalf("save %s: %v", storagePath, err)
	}
}

func TestLocalStatReportsAFile(t *testing.T) {
	st := newTestLocal(t)
	writeFile(t, st, "docs/report.txt", "hello")

	info, err := st.Stat(context.Background(), "docs/report.txt")
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Name != "report.txt" || info.Path != "docs/report.txt" || info.Size != 5 || info.IsDir {
		t.Fatalf("stat = %+v, want report.txt/5 bytes under docs", info)
	}
}

func TestLocalStatReportsMissingPaths(t *testing.T) {
	st := newTestLocal(t)
	if _, err := st.Stat(context.Background(), "nope.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat error = %v, want ErrNotExist", err)
	}
}

func TestLocalDeleteRemovesAFile(t *testing.T) {
	st := newTestLocal(t)
	writeFile(t, st, "gone.txt", "bytes")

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

// A directory must never be removed by a file delete: the console offers no
// tree delete, so accepting one would be a destructive surprise.
func TestLocalDeleteRefusesDirectories(t *testing.T) {
	st := newTestLocal(t)
	writeFile(t, st, "album/one.txt", "1")
	writeFile(t, st, "album/two.txt", "2")

	err := st.Delete(context.Background(), "album")
	if !errors.Is(err, storagetypes.ErrDirectory) {
		t.Fatalf("delete directory error = %v, want ErrDirectory", err)
	}
	for _, name := range []string{"album/one.txt", "album/two.txt"} {
		exists, err := st.Exists(context.Background(), name)
		if err != nil {
			t.Fatalf("exists %s: %v", name, err)
		}
		if !exists {
			t.Fatalf("%s was removed by a refused directory delete", name)
		}
	}
}

func TestLocalCopyRefusesAnExistingTarget(t *testing.T) {
	st := newTestLocal(t)
	writeFile(t, st, "source.txt", "mine")
	writeFile(t, st, "target.txt", "theirs")

	_, err := st.Copy(context.Background(), "source.txt", "target.txt", false)
	if !errors.Is(err, storagetypes.ErrAlreadyExists) {
		t.Fatalf("copy error = %v, want ErrAlreadyExists", err)
	}
	if got := readFile(t, st, "target.txt"); got != "theirs" {
		t.Fatalf("target content = %q, want theirs", got)
	}
}

func TestLocalCopyOverwritesWhenAsked(t *testing.T) {
	st := newTestLocal(t)
	writeFile(t, st, "source.txt", "mine")
	writeFile(t, st, "target.txt", "theirs")

	stored, err := st.Copy(context.Background(), "source.txt", "target.txt", true)
	if err != nil {
		t.Fatalf("copy: %v", err)
	}
	if stored != "target.txt" {
		t.Fatalf("stored path = %q, want target.txt", stored)
	}
	if got := readFile(t, st, "target.txt"); got != "mine" {
		t.Fatalf("target content = %q, want mine", got)
	}
	if got := readFile(t, st, "source.txt"); got != "mine" {
		t.Fatalf("source content = %q, want mine (copy keeps it)", got)
	}
}

func TestLocalCopyCreatesMissingDirectories(t *testing.T) {
	st := newTestLocal(t)
	writeFile(t, st, "source.txt", "bytes")

	if _, err := st.Copy(context.Background(), "source.txt", "nested/deeper/copy.txt", false); err != nil {
		t.Fatalf("copy: %v", err)
	}
	if got := readFile(t, st, "nested/deeper/copy.txt"); got != "bytes" {
		t.Fatalf("copied content = %q, want bytes", got)
	}
}

func TestLocalMoveRenamesTheSource(t *testing.T) {
	st := newTestLocal(t)
	writeFile(t, st, "before.txt", "payload")

	stored, err := st.Move(context.Background(), "before.txt", "after.txt", false)
	if err != nil {
		t.Fatalf("move: %v", err)
	}
	if stored != "after.txt" {
		t.Fatalf("stored path = %q, want after.txt", stored)
	}
	exists, err := st.Exists(context.Background(), "before.txt")
	if err != nil {
		t.Fatalf("exists: %v", err)
	}
	if exists {
		t.Fatal("the source still exists after a move")
	}
	if got := readFile(t, st, "after.txt"); got != "payload" {
		t.Fatalf("moved content = %q, want payload", got)
	}
}

func TestLocalMoveRefusesAnExistingTarget(t *testing.T) {
	st := newTestLocal(t)
	writeFile(t, st, "source.txt", "mine")
	writeFile(t, st, "target.txt", "theirs")

	_, err := st.Move(context.Background(), "source.txt", "target.txt", false)
	if !errors.Is(err, storagetypes.ErrAlreadyExists) {
		t.Fatalf("move error = %v, want ErrAlreadyExists", err)
	}
	if got := readFile(t, st, "target.txt"); got != "theirs" {
		t.Fatalf("target content = %q, want theirs", got)
	}
	if got := readFile(t, st, "source.txt"); got != "mine" {
		t.Fatalf("source content = %q, want mine (the move was refused)", got)
	}
}

// A path that climbs out of the base must be rejected by every operation, not
// just by save.
func TestLocalOperationsRejectTraversal(t *testing.T) {
	st := newTestLocal(t)
	writeFile(t, st, "inside.txt", "bytes")

	ctx := context.Background()
	if _, err := st.Stat(ctx, "../outside.txt"); !errors.Is(err, storagetypes.ErrPathEscape) {
		t.Fatalf("stat error = %v, want ErrPathEscape", err)
	}
	if _, err := st.Copy(ctx, "inside.txt", "../outside.txt", false); !errors.Is(err, storagetypes.ErrPathEscape) {
		t.Fatalf("copy error = %v, want ErrPathEscape", err)
	}
	if _, err := st.Move(ctx, "inside.txt", "../../outside.txt", false); !errors.Is(err, storagetypes.ErrPathEscape) {
		t.Fatalf("move error = %v, want ErrPathEscape", err)
	}
	if err := st.Delete(ctx, "../outside.txt"); !errors.Is(err, storagetypes.ErrPathEscape) {
		t.Fatalf("delete error = %v, want ErrPathEscape", err)
	}
}

func readFile(t *testing.T, st *Local, storagePath string) string {
	t.Helper()
	reader, _, err := st.OpenFile(context.Background(), storagePath)
	if err != nil {
		t.Fatalf("open %s: %v", storagePath, err)
	}
	defer reader.Close()
	content, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read %s: %v", storagePath, err)
	}
	return string(content)
}
