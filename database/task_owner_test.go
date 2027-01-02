package database

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"gorm.io/gorm"

	"github.com/krau/SaveAny-Bot/pkg/enums/taskstatus"
)

// openTestDBAt opens a database at a known path and records it as the process
// database path, which the snapshot helpers need.
func openTestDBAt(t *testing.T, path string) {
	t.Helper()
	previous, previousPath := db, dbPath
	g, err := gorm.Open(GetDialect(path), &gorm.Config{})
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	db, dbPath = g, path
	t.Cleanup(func() {
		if sqlDB, err := g.DB(); err == nil {
			_ = sqlDB.Close()
		}
		db, dbPath = previous, previousPath
	})
}

func seedTaskRecords(t *testing.T, ctx context.Context, owners ...uint) {
	t.Helper()
	for i, owner := range owners {
		record := &TaskRecord{
			TaskID:      "task-" + string(rune('a'+i)),
			Type:        "tgfiles",
			Title:       "file",
			Status:      taskstatus.Completed.String(),
			Source:      "bot",
			OwnerUserID: owner,
		}
		if err := CreateTaskRecord(ctx, record); err != nil {
			t.Fatalf("create record %d: %v", i, err)
		}
	}
}

func TestListTaskRecordsOwnerFilter(t *testing.T) {
	restore := openTestDB(t)
	defer restore()
	ctx := context.Background()
	if err := migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	seedTaskRecords(t, ctx, 0, 1, 2)

	records, total, err := ListTaskRecords(ctx, TaskFilter{})
	if err != nil {
		t.Fatalf("list all: %v", err)
	}
	if total != 3 || len(records) != 3 {
		t.Fatalf("unfiltered list = %d rows (total %d), want 3", len(records), total)
	}

	ownerless := uint(0)
	records, total, err = ListTaskRecords(ctx, TaskFilter{OwnerUserID: &ownerless})
	if err != nil {
		t.Fatalf("list ownerless: %v", err)
	}
	if total != 1 || len(records) != 1 || records[0].OwnerUserID != 0 {
		t.Fatalf("ownerless list = %d rows (total %d), want the single ownerless row", len(records), total)
	}

	first := uint(1)
	records, total, err = ListTaskRecords(ctx, TaskFilter{OwnerUserID: &first})
	if err != nil {
		t.Fatalf("list owner 1: %v", err)
	}
	if total != 1 || len(records) != 1 || records[0].OwnerUserID != 1 {
		t.Fatalf("owner 1 list = %d rows (total %d), want 1", len(records), total)
	}
}

// A database created before task ownership existed is at schema 3. The upgrade
// must add the column and leave a verified snapshot of the pre-upgrade file.
func TestMigrationAddsOwnerColumnWithSnapshot(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "saveany.db")
	openTestDBAt(t, path)
	if err := migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	// Rewind to the v3 shape: no owner column, migration 4 not recorded.
	// The index has to go first: SQLite refuses to drop a column an index
	// still references.
	if err := db.WithContext(ctx).Exec("DROP INDEX IF EXISTS idx_task_records_owner_user_id").Error; err != nil {
		t.Fatalf("drop owner index: %v", err)
	}
	if err := db.WithContext(ctx).Exec("ALTER TABLE task_records DROP COLUMN owner_user_id").Error; err != nil {
		t.Fatalf("drop owner_user_id: %v", err)
	}
	// Every later migration is withdrawn too, so the database reports schema 3
	// no matter how many versions this build knows.
	if err := db.WithContext(ctx).Exec("DELETE FROM schema_migrations WHERE version >= 4").Error; err != nil {
		t.Fatalf("rewind schema version: %v", err)
	}

	if err := snapshotBeforeMigration(ctx); err != nil {
		t.Fatalf("snapshot before migration: %v", err)
	}
	snapshot := snapshotPath(path, 3)
	if _, err := os.Stat(snapshot); err != nil {
		t.Fatalf("pre-migration snapshot missing: %v", err)
	}
	if err := VerifySnapshot(snapshot); err != nil {
		t.Fatalf("snapshot is not restorable: %v", err)
	}

	if err := migrate(ctx); err != nil {
		t.Fatalf("migrate to the current schema: %v", err)
	}
	var present int64
	if err := db.WithContext(ctx).Raw("SELECT COUNT(*) FROM pragma_table_info('task_records') WHERE name = 'owner_user_id'").Scan(&present).Error; err != nil || present != 1 {
		t.Fatalf("owner_user_id count = %d (err=%v), want 1", present, err)
	}
	var version int
	if err := db.WithContext(ctx).Raw("SELECT COALESCE(MAX(version), 0) FROM schema_migrations").Scan(&version).Error; err != nil || version != CurrentSchemaVersion {
		t.Fatalf("schema version = %d (err=%v), want %d", version, err, CurrentSchemaVersion)
	}
}

// A database stamped at the current version but missing the column must be
// repaired on boot, and the repair must prove it worked.
func TestEnsureForkSchemaRepairsOwnerColumn(t *testing.T) {
	restore := openTestDB(t)
	defer restore()
	ctx := context.Background()
	if err := migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	// The index has to go first: SQLite refuses to drop a column an index
	// still references.
	if err := db.WithContext(ctx).Exec("DROP INDEX IF EXISTS idx_task_records_owner_user_id").Error; err != nil {
		t.Fatalf("drop owner index: %v", err)
	}
	if err := db.WithContext(ctx).Exec("ALTER TABLE task_records DROP COLUMN owner_user_id").Error; err != nil {
		t.Fatalf("drop owner_user_id: %v", err)
	}
	if !forkSchemaMissing(ctx) {
		t.Fatal("missing owner column was not detected")
	}
	if err := EnsureForkSchema(ctx); err != nil {
		t.Fatalf("repair: %v", err)
	}
	if forkSchemaMissing(ctx) {
		t.Fatal("schema is still incomplete after repair")
	}
	var present int64
	if err := db.WithContext(ctx).Raw("SELECT COUNT(*) FROM pragma_table_info('task_records') WHERE name = 'owner_user_id'").Scan(&present).Error; err != nil || present != 1 {
		t.Fatalf("owner_user_id count = %d (err=%v), want 1", present, err)
	}
}

func TestSnapshotForUpgradeIsReusedWhenIntact(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "saveany.db")
	openTestDBAt(t, path)
	if err := migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	first, err := SnapshotForUpgrade(ctx)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if first != snapshotPath(path, CurrentSchemaVersion) {
		t.Fatalf("snapshot path = %q", first)
	}
	second, err := SnapshotForUpgrade(ctx)
	if err != nil {
		t.Fatalf("second snapshot: %v", err)
	}
	if second != first {
		t.Fatalf("second call wrote %q, want the existing %q", second, first)
	}
}
