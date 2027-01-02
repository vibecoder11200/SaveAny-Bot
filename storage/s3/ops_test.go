package s3

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/krau/SaveAny-Bot/database"
	"github.com/krau/SaveAny-Bot/pkg/storagetypes"
)

// newMoveStorage builds an S3 storage bound to a database, which Move needs to
// record its intent.
func newMoveStorage(t *testing.T) (*S3, *fakeBucket) {
	t.Helper()
	st, bucket := newFakeS3(t)
	st.config.BaseConfig.ID = 7
	database.Init(t.Context(), filepath.Join(t.TempDir(), "move.db"))
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Error(err)
		}
	})
	return st, bucket
}

func TestS3StatReportsSize(t *testing.T) {
	st, bucket := newFakeS3(t)
	bucket.objects["docs/report.txt"] = "hello"

	info, err := st.Stat(context.Background(), "docs/report.txt")
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Size != 5 || info.IsDir || info.Path != "docs/report.txt" {
		t.Fatalf("stat = %+v, want a 5 byte object at docs/report.txt", info)
	}
}

func TestS3StatReportsMissingKeys(t *testing.T) {
	st, _ := newFakeS3(t)
	if _, err := st.Stat(context.Background(), "missing.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat error = %v, want ErrNotExist", err)
	}
}

func TestS3DeleteRemovesTheKey(t *testing.T) {
	st, bucket := newFakeS3(t)
	bucket.objects["gone.txt"] = "bytes"

	if err := st.Delete(context.Background(), "gone.txt"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, exists := bucket.objects["gone.txt"]; exists {
		t.Fatal("the key still exists after delete")
	}
}

func TestS3CopyRefusesAnExistingTarget(t *testing.T) {
	st, bucket := newFakeS3(t)
	bucket.objects["source.txt"] = "mine"
	bucket.objects["target.txt"] = "theirs"

	_, err := st.Copy(context.Background(), "source.txt", "target.txt", false)
	if !errors.Is(err, storagetypes.ErrAlreadyExists) {
		t.Fatalf("copy error = %v, want ErrAlreadyExists", err)
	}
	if got := bucket.objects["target.txt"]; got != "theirs" {
		t.Fatalf("target = %q, want theirs", got)
	}
}

func TestS3CopyOverwritesWhenAsked(t *testing.T) {
	st, bucket := newFakeS3(t)
	bucket.objects["source.txt"] = "mine"
	bucket.objects["target.txt"] = "theirs"

	stored, err := st.Copy(context.Background(), "source.txt", "target.txt", true)
	if err != nil {
		t.Fatalf("copy: %v", err)
	}
	if stored != "target.txt" {
		t.Fatalf("stored path = %q, want target.txt", stored)
	}
	if got := bucket.objects["target.txt"]; got != "mine" {
		t.Fatalf("target = %q, want mine", got)
	}
	if got := bucket.objects["source.txt"]; got != "mine" {
		t.Fatalf("source = %q, want mine (a copy keeps it)", got)
	}
}

func TestS3MoveCopiesThenDeletes(t *testing.T) {
	st, bucket := newMoveStorage(t)
	bucket.objects["before.txt"] = "payload"

	stored, err := st.Move(context.Background(), "before.txt", "after.txt", false)
	if err != nil {
		t.Fatalf("move: %v", err)
	}
	if stored != "after.txt" {
		t.Fatalf("stored path = %q, want after.txt", stored)
	}
	if got := bucket.objects["after.txt"]; got != "payload" {
		t.Fatalf("moved object = %q, want payload", got)
	}
	if _, exists := bucket.objects["before.txt"]; exists {
		t.Fatal("the source key still exists after a move")
	}
	intents, err := database.ListFileMoveIntents(context.Background(), 7)
	if err != nil {
		t.Fatalf("list intents: %v", err)
	}
	if len(intents) != 0 {
		t.Fatalf("move left %d intent(s) behind", len(intents))
	}
}

// A move that crashed after the copy is finished by ResumeMoves: the source is
// removed and the intent cleared.
func TestS3ResumeMovesFinishesTheDelete(t *testing.T) {
	st, bucket := newMoveStorage(t)
	bucket.objects["before.txt"] = "payload"
	bucket.objects["after.txt"] = "payload"
	if err := database.RecordFileMoveIntent(context.Background(), 7, "before.txt", "after.txt", false); err != nil {
		t.Fatalf("record intent: %v", err)
	}

	if err := st.ResumeMoves(context.Background()); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if _, exists := bucket.objects["before.txt"]; exists {
		t.Fatal("the resuming move did not remove the source")
	}
	if got := bucket.objects["after.txt"]; got != "payload" {
		t.Fatalf("target = %q, want payload", got)
	}
	intents, err := database.ListFileMoveIntents(context.Background(), 7)
	if err != nil {
		t.Fatalf("list intents: %v", err)
	}
	if len(intents) != 0 {
		t.Fatalf("resume left %d intent(s) behind", len(intents))
	}
}

// If the copy never landed, the resume performs the whole move.
func TestS3ResumeMovesRedoesAMissingCopy(t *testing.T) {
	st, bucket := newMoveStorage(t)
	bucket.objects["before.txt"] = "payload"
	if err := database.RecordFileMoveIntent(context.Background(), 7, "before.txt", "after.txt", false); err != nil {
		t.Fatalf("record intent: %v", err)
	}

	if err := st.ResumeMoves(context.Background()); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if got := bucket.objects["after.txt"]; got != "payload" {
		t.Fatalf("target = %q, want payload", got)
	}
	if _, exists := bucket.objects["before.txt"]; exists {
		t.Fatal("the source survived the resumed move")
	}
}

// A target holding a different object is not ours: the resume must leave the
// source alone instead of deleting it.
func TestS3ResumeMovesLeavesAForeignTargetAlone(t *testing.T) {
	st, bucket := newMoveStorage(t)
	bucket.objects["before.txt"] = "payload"
	bucket.objects["after.txt"] = "someone else's bytes"
	if err := database.RecordFileMoveIntent(context.Background(), 7, "before.txt", "after.txt", false); err != nil {
		t.Fatalf("record intent: %v", err)
	}

	if err := st.ResumeMoves(context.Background()); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if _, exists := bucket.objects["before.txt"]; !exists {
		t.Fatal("the source was deleted even though the target holds another object")
	}
	if got := bucket.objects["after.txt"]; got != "someone else's bytes" {
		t.Fatalf("target = %q, want the foreign object untouched", got)
	}
}

func TestS3MoveWithoutAStorageIDIsRefused(t *testing.T) {
	st, bucket := newFakeS3(t)
	bucket.objects["before.txt"] = "payload"

	_, err := st.Move(context.Background(), "before.txt", "after.txt", false)
	if !errors.Is(err, storagetypes.ErrStorageIDUnbound) {
		t.Fatalf("move error = %v, want ErrStorageIDUnbound", err)
	}
}

func TestS3CopyRejectsTraversal(t *testing.T) {
	st, _ := newFakeS3(t)
	if _, err := st.Copy(context.Background(), "../escape.txt", "inside.txt", false); !errors.Is(err, storagetypes.ErrPathEscape) {
		t.Fatalf("copy error = %v, want ErrPathEscape", err)
	}
}
