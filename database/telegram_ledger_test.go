package database

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestMigrationFourToFiveAddsTheTelegramLedger walks the schema from version 4
// to 5 on a seeded database: the ledger columns, the media-group tables and the
// move intents appear, existing saved-file rows stay unmapped, and the
// pre-migration snapshot names version 4.
func TestMigrationFourToFiveAddsTheTelegramLedger(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ledger.db")
	openTestDBAt(t, path)
	ctx := context.Background()

	// Bring the schema to version 4 only, exactly as the previous release left
	// it: the ledger columns and the media-group tables do not exist yet.
	if err := db.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY,
		applied_at DATETIME NOT NULL
	)`).Error; err != nil {
		t.Fatalf("create schema table: %v", err)
	}
	for _, migration := range schemaMigrations {
		if migration.version > 4 {
			continue
		}
		if err := migration.up(db); err != nil {
			t.Fatalf("apply migration %d: %v", migration.version, err)
		}
		if err := db.Exec(
			"INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)",
			migration.version, time.Now().UTC(),
		).Error; err != nil {
			t.Fatalf("record migration %d: %v", migration.version, err)
		}
	}
	// A row saved by the previous release: its message id was never recorded.
	if err := db.Exec(
		"INSERT INTO telegram_saved_files (storage_id, storage_path, created_at) VALUES (?, ?, ?)",
		3, "old/legacy.bin", time.Now().UTC(),
	).Error; err != nil {
		t.Fatalf("seed legacy row: %v", err)
	}

	if err := snapshotBeforeMigration(ctx); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if _, err := os.Stat(path + ".pre-v4"); err != nil {
		t.Fatalf("expected a version 4 snapshot: %v", err)
	}
	if err := migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if applied, err := appliedSchemaVersion(ctx); err != nil || applied != CurrentSchemaVersion {
		t.Fatalf("applied version = %d (%v), want %d", applied, err, CurrentSchemaVersion)
	}
	missing := db.Migrator()
	for _, table := range []any{&TelegramMediaGroup{}, &TelegramMediaGroupItem{}, &FileMoveIntent{}} {
		if !missing.HasTable(table) {
			t.Fatalf("migration 5 did not create %T", table)
		}
	}
	for _, column := range []string{"MessageID", "ChatID", "GroupID", "Size", "ClientKind", "Mapped"} {
		if !missing.HasColumn(&TelegramSavedFile{}, column) {
			t.Fatalf("migration 5 did not add telegram_saved_files.%s", column)
		}
	}

	legacy, err := GetTelegramSaved(ctx, 3, "old/legacy.bin")
	if err != nil {
		t.Fatalf("read legacy row: %v", err)
	}
	if legacy.Mapped || legacy.MessageID != 0 {
		t.Fatalf("legacy row = %+v, want it unmapped", legacy)
	}
	if err := snapshotBeforeMigration(ctx); err != nil {
		t.Fatalf("snapshot after migrating: %v", err)
	}
	if _, err := os.Stat(path + ".pre-v5"); err == nil {
		t.Fatal("a current database must not be snapshotted again")
	}
}

func TestEnsureForkSchemaRepairsTheTelegramLedger(t *testing.T) {
	restore := openTestDB(t)
	defer restore()
	ctx := context.Background()
	if err := migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	// A database stamped 5 by a release that never added the ledger columns.
	if err := db.Exec("DROP TABLE telegram_media_group_items").Error; err != nil {
		t.Fatalf("drop group items: %v", err)
	}
	if err := db.Exec("ALTER TABLE telegram_saved_files DROP COLUMN mapped").Error; err != nil {
		t.Fatalf("drop mapped column: %v", err)
	}
	if !forkSchemaMissing(ctx) {
		t.Fatal("a missing ledger object was not detected")
	}
	if err := EnsureForkSchema(ctx); err != nil {
		t.Fatalf("repair: %v", err)
	}
	if forkSchemaMissing(ctx) {
		t.Fatal("the repair did not converge")
	}
}

// Deleting a path must take its dedup rows with it, and a move must carry them
// to the new path; otherwise the next save skips a file that is gone.
func TestDedupRowsFollowDeleteAndMove(t *testing.T) {
	restore := openTestDB(t)
	defer restore()
	ctx := context.Background()
	if err := migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if _, err := db.Exec("PRAGMA foreign_keys = OFF").DB(); err != nil {
		t.Fatalf("pragma: %v", err)
	}
	if err := RecordDedupWithSource(ctx, 5, 3, "file-1", "hash-1", 10, "docs/report.pdf", 1, 2); err != nil {
		t.Fatalf("record dedup: %v", err)
	}

	users, err := DeleteDedupByPath(ctx, 3, "docs/report.pdf")
	if err != nil {
		t.Fatalf("delete dedup: %v", err)
	}
	if len(users) != 1 || users[0] != 5 {
		t.Fatalf("affected users = %v, want [5]", users)
	}
	if DedupHasFileID(ctx, 5, 3, "file-1") {
		t.Fatal("the dedup row survived the delete")
	}

	if err := RecordDedupWithSource(ctx, 5, 3, "file-2", "hash-2", 10, "docs/old.pdf", 1, 3); err != nil {
		t.Fatalf("record dedup: %v", err)
	}
	moved, err := RewriteDedupPath(ctx, 3, "docs/old.pdf", "docs/new.pdf")
	if err != nil {
		t.Fatalf("rewrite dedup: %v", err)
	}
	if moved != 1 {
		t.Fatalf("rewritten rows = %d, want 1", moved)
	}
	var path string
	if err := db.WithContext(ctx).Model(&SavedFileDedup{}).
		Where("storage_id = ? AND file_unique_id = ?", 3, "file-2").
		Pluck("storage_path", &path).Error; err != nil {
		t.Fatalf("read dedup path: %v", err)
	}
	if path != "docs/new.pdf" {
		t.Fatalf("dedup path = %q, want docs/new.pdf", path)
	}
}
