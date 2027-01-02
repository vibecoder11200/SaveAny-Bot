package database

import (
	"context"
	"errors"
	"testing"
)

func mustTelegramSavedExists(t *testing.T, ctx context.Context, storageID uint, storagePath string) bool {
	t.Helper()
	exists, err := TelegramSavedExists(ctx, storageID, storagePath)
	if err != nil {
		t.Fatalf("exists(%d, %q): %v", storageID, storagePath, err)
	}
	return exists
}

func TestTelegramSavedLedger(t *testing.T) {
	restore := openTestDB(t)
	defer restore()
	ctx := context.Background()
	if err := migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	if mustTelegramSavedExists(t, ctx, 5, "a/b.mp4") {
		t.Fatal("empty ledger must not report exists")
	}
	if err := RecordTelegramSaved(ctx, 5, "a/b.mp4", "", "c/d.mp4"); err != nil {
		t.Fatalf("record: %v", err)
	}
	if !mustTelegramSavedExists(t, ctx, 5, "a/b.mp4") || !mustTelegramSavedExists(t, ctx, 5, "c/d.mp4") {
		t.Fatal("recorded paths must exist")
	}
	if mustTelegramSavedExists(t, ctx, 6, "a/b.mp4") {
		t.Fatal("different storage id must not match")
	}
	if mustTelegramSavedExists(t, ctx, 5, "a/c.mp4") {
		t.Fatal("different path must not match")
	}
	if mustTelegramSavedExists(t, ctx, 5, "") {
		t.Fatal("empty path must short-circuit to false")
	}
	// Re-recording the same row is a no-op, not an error.
	if err := RecordTelegramSaved(ctx, 5, "a/b.mp4"); err != nil {
		t.Fatalf("re-record: %v", err)
	}
	var count int64
	if err := db.WithContext(ctx).Model(&TelegramSavedFile{}).
		Where("storage_id = ?", 5).Count(&count).Error; err != nil || count != 2 {
		t.Fatalf("ledger rows = %d (err=%v), want 2", count, err)
	}

	n, err := PurgeTelegramSavedByStorage(ctx, 5)
	if err != nil || n != 2 {
		t.Fatalf("purge = %d rows (err=%v), want 2", n, err)
	}
	if mustTelegramSavedExists(t, ctx, 5, "a/b.mp4") {
		t.Fatal("purged path must not exist")
	}
}

func TestClaimTelegramSavedDecidesTheWinner(t *testing.T) {
	restore := openTestDB(t)
	defer restore()
	ctx := context.Background()
	if err := migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	if err := ClaimTelegramSaved(ctx, 7, "album/photo.jpg"); err != nil {
		t.Fatalf("first claim: %v", err)
	}
	if err := ClaimTelegramSaved(ctx, 7, "album/photo.jpg"); !errors.Is(err, ErrTelegramSavedConflict) {
		t.Fatalf("second claim = %v, want ErrTelegramSavedConflict", err)
	}
	// The same path on another storage is a different slot.
	if err := ClaimTelegramSaved(ctx, 8, "album/photo.jpg"); err != nil {
		t.Fatalf("claim on another storage: %v", err)
	}
	if !mustTelegramSavedExists(t, ctx, 7, "album/photo.jpg") {
		t.Fatal("a claim must be visible to the ledger")
	}

	if err := ReleaseTelegramSaved(ctx, 7, "album/photo.jpg"); err != nil {
		t.Fatalf("release: %v", err)
	}
	if mustTelegramSavedExists(t, ctx, 7, "album/photo.jpg") {
		t.Fatal("released path must be free again")
	}
	if err := ClaimTelegramSaved(ctx, 7, "album/photo.jpg"); err != nil {
		t.Fatalf("re-claim after release: %v", err)
	}
}
