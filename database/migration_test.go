package database

import (
	"context"
	"path/filepath"
	"testing"

	"gorm.io/gorm"
)

// openTestDB opens a throwaway SQLite database and points the package-global
// handle at it. The returned close func restores the previous handle.
//
// The default ncruces WASM driver cannot open absolute Windows paths
// (pre-existing upstream defect, unaffected by the fork); those tests run
// with -tags sqlite_glebarez, so an open failure here skips instead of fail.
func openTestDB(t *testing.T) func() {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.db")
	prev := db
	g, err := gorm.Open(GetDialect(path), &gorm.Config{})
	if err != nil {
		// No skip: a driver that cannot open a temp database is exactly the
		// silent-green failure this upgrade path must not hide.
		t.Fatalf("open test database: %v", err)
	}
	db = g
	return func() {
		sqlDB, err := g.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
		db = prev
	}
}

// TestMigrationV1ToV2 upgrades a database carrying exactly the upstream v1
// schema (migration 1 only) to the fork schema, then checks every fork
// column, table and index exists. This is the shape a production v1 install
// has on disk before the fork's first boot.
func TestMigrationV1ToV2(t *testing.T) {
	restore := openTestDB(t)
	defer restore()
	ctx := context.Background()

	// Baseline: only migration 1.
	if err := db.WithContext(ctx).Exec(`
CREATE TABLE IF NOT EXISTS schema_migrations (
	version INTEGER PRIMARY KEY,
	applied_at DATETIME NOT NULL
)`).Error; err != nil {
		t.Fatalf("create schema_migrations: %v", err)
	}
	if err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := baselineSchema(tx); err != nil {
			return err
		}
		return tx.Exec(
			"INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)",
			1, "2026-01-01 00:00:00",
		).Error
	}); err != nil {
		t.Fatalf("apply baseline: %v", err)
	}

	// Upgrade to the fork schema.
	if err := migrate(ctx); err != nil {
		t.Fatalf("migrate to v2: %v", err)
	}

	assertColumn := func(table, column string) {
		t.Helper()
		var count int64
		err := db.WithContext(ctx).Raw(
			"SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?", table, column,
		).Scan(&count).Error
		if err != nil || count != 1 {
			t.Errorf("column %s.%s missing after upgrade (err=%v, count=%d)", table, column, err, count)
		}
	}
	assertColumn("users", "media_filter")
	assertColumn("watch_chats", "media_type")
	assertColumn("watch_chats", "storage_id")
	assertColumn("watch_chats", "dir_path")
	assertColumn("watch_chats", "last_message_id")
	for _, table := range []string{"saved_file_dedups", "telegram_saved_files"} {
		var count int64
		if err := db.WithContext(ctx).Raw(
			"SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name = ?", table,
		).Scan(&count).Error; err != nil || count != 1 {
			t.Errorf("table %s missing after upgrade (err=%v)", table, err)
		}
	}
	for _, idx := range []string{"idx_dedup_fileid", "idx_dedup_hash", "idx_dedup_chat"} {
		var count int64
		if err := db.WithContext(ctx).Raw(
			"SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name = ?", idx,
		).Scan(&count).Error; err != nil || count != 1 {
			t.Errorf("index %s missing after upgrade (err=%v)", idx, err)
		}
	}

	var version int
	if err := db.WithContext(ctx).Raw(
		"SELECT COALESCE(MAX(version), 0) FROM schema_migrations",
	).Scan(&version).Error; err != nil || version != CurrentSchemaVersion {
		t.Errorf("schema version after upgrade = %d (err=%v), want %d", version, err, CurrentSchemaVersion)
	}
}

// TestMigrationFreshDB runs the full migration list on an empty database:
// fresh installs must boot with the complete fork schema in one pass.
func TestMigrationFreshDB(t *testing.T) {
	restore := openTestDB(t)
	defer restore()
	ctx := context.Background()

	if err := migrate(ctx); err != nil {
		t.Fatalf("migrate fresh db: %v", err)
	}
	var version int
	if err := db.WithContext(ctx).Raw(
		"SELECT COALESCE(MAX(version), 0) FROM schema_migrations",
	).Scan(&version).Error; err != nil || version != CurrentSchemaVersion {
		t.Fatalf("schema version = %d (err=%v), want %d", version, err, CurrentSchemaVersion)
	}
}

// TestDedupPartialUniques proves the migration's partial unique indexes
// actually deduplicate: re-inserting the same (user, storage, file-id) or
// (user, storage, hash) row must not create a second row, while empty-string
// keys (non-TG files, resends) must coexist freely — the exact property
// OnConflict DoNothing relies on.
func TestDedupPartialUniques(t *testing.T) {
	restore := openTestDB(t)
	defer restore()
	ctx := context.Background()

	if err := migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	row := SavedFileDedup{
		UserID: 1, StorageID: 2, FileUniqueID: "doc:42", ContentHash: "abc",
		Size: 10, StoragePath: "x.mp4", ChatID: 100, MessageID: 7,
	}
	if err := db.WithContext(ctx).Create(&row).Error; err != nil {
		t.Fatalf("insert dedup row: %v", err)
	}
	dup := row
	dup.ID = 0
	dup.StoragePath = "y.mp4"
	if err := db.WithContext(ctx).Create(&dup).Error; err == nil {
		t.Fatal("re-insert with same file-id+hash must violate the partial unique indexes")
	}

	// Empty file ids must not collide with each other (resends, non-TG).
	emptyA := SavedFileDedup{UserID: 1, StorageID: 2, StoragePath: "a.bin"}
	emptyB := SavedFileDedup{UserID: 1, StorageID: 2, StoragePath: "b.bin"}
	if err := db.WithContext(ctx).Create(&emptyA).Error; err != nil {
		t.Fatalf("insert empty-key row A: %v", err)
	}
	if err := db.WithContext(ctx).Create(&emptyB).Error; err != nil {
		t.Fatalf("two empty-key rows must coexist: %v", err)
	}

	// Same file-id on a different user or storage is a different scope.
	otherUser := SavedFileDedup{UserID: 9, StorageID: 2, FileUniqueID: "doc:42", StoragePath: "z.mp4"}
	otherStorage := SavedFileDedup{UserID: 1, StorageID: 3, FileUniqueID: "doc:42", StoragePath: "z.mp4"}
	if err := db.WithContext(ctx).Create(&otherUser).Error; err != nil {
		t.Fatalf("same file-id under another user must be allowed: %v", err)
	}
	if err := db.WithContext(ctx).Create(&otherStorage).Error; err != nil {
		t.Fatalf("same file-id under another storage must be allowed: %v", err)
	}

	// telegram_saved_files keeps its plain unique (storage_id, storage_path).
	led := TelegramSavedFile{StorageID: 2, StoragePath: "x.mp4"}
	if err := db.WithContext(ctx).Create(&led).Error; err != nil {
		t.Fatalf("insert ledger row: %v", err)
	}
	ledDup := led
	ledDup.ID = 0
	if err := db.WithContext(ctx).Create(&ledDup).Error; err == nil {
		t.Fatal("re-insert of identical ledger row must violate the unique index")
	}
}

// schemaObjectCount counts sqlite_master rows of the given type and name.
func schemaObjectCount(t *testing.T, ctx context.Context, kind, name string) int64 {
	t.Helper()
	var count int64
	if err := db.WithContext(ctx).Raw(
		"SELECT COUNT(*) FROM sqlite_master WHERE type = ? AND name = ?", kind, name,
	).Scan(&count).Error; err != nil {
		t.Fatalf("count %s %s: %v", kind, name, err)
	}
	return count
}

func assertColumnExists(t *testing.T, ctx context.Context, table, column string) {
	t.Helper()
	var count int64
	if err := db.WithContext(ctx).Raw(
		"SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?", table, column,
	).Scan(&count).Error; err != nil || count != 1 {
		t.Errorf("column %s.%s missing (err=%v, count=%d)", table, column, err, count)
	}
}

// TestMigrationV2ToV3AddsMergeForward upgrades a fork schema-2 database (the
// production shape before this merge) and asserts upstream's step lands as v3:
// users.merge_forward is added, the existing row survives, and the recorded
// version is 3. Upstream claims version 2 for the same column; renumerating is
// the only way GORM ever adds it to an existing fork install.
func TestMigrationV2ToV3AddsMergeForward(t *testing.T) {
	restore := openTestDB(t)
	defer restore()
	ctx := context.Background()

	if err := db.WithContext(ctx).Exec(`
CREATE TABLE IF NOT EXISTS schema_migrations (
	version INTEGER PRIMARY KEY,
	applied_at DATETIME NOT NULL
)`).Error; err != nil {
		t.Fatalf("create schema_migrations: %v", err)
	}
	if err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := baselineSchema(tx); err != nil {
			return err
		}
		return tx.Exec("INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)", 1, "2026-01-01 00:00:00").Error
	}); err != nil {
		t.Fatalf("apply baseline: %v", err)
	}
	if err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := forkTables(tx); err != nil {
			return err
		}
		return tx.Exec("INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)", 2, "2026-01-02 00:00:00").Error
	}); err != nil {
		t.Fatalf("apply fork schema: %v", err)
	}

	user := User{ChatID: 4242}
	if err := db.WithContext(ctx).Create(&user).Error; err != nil {
		t.Fatalf("insert user: %v", err)
	}
	// Rewind to the pre-merge fork shape: the column did not exist at v2.
	if err := db.WithContext(ctx).Exec("ALTER TABLE users DROP COLUMN merge_forward").Error; err != nil {
		t.Fatalf("drop merge_forward to simulate a v2 database: %v", err)
	}
	if schemaObjectCount(t, ctx, "table", "schema_migrations") != 1 {
		t.Fatal("schema_migrations missing")
	}
	var pre int64
	if err := db.WithContext(ctx).Raw("SELECT COUNT(*) FROM pragma_table_info('users') WHERE name = 'merge_forward'").Scan(&pre).Error; err != nil || pre != 0 {
		t.Fatalf("merge_forward present before upgrade (count=%d, err=%v)", pre, err)
	}

	if err := migrate(ctx); err != nil {
		t.Fatalf("migrate to the current schema: %v", err)
	}

	assertColumnExists(t, ctx, "users", "merge_forward")
	var version int
	if err := db.WithContext(ctx).Raw("SELECT COALESCE(MAX(version), 0) FROM schema_migrations").Scan(&version).Error; err != nil || version != CurrentSchemaVersion {
		t.Errorf("schema version after upgrade = %d (err=%v), want %d", version, err, CurrentSchemaVersion)
	}
	got, err := GetUserByChatID(ctx, 4242)
	if err != nil {
		t.Fatalf("user row lost by migration: %v", err)
	}
	if got.ID != user.ID || got.MergeForward {
		t.Errorf("user after upgrade = %+v (id want %d, merge_forward want false)", got, user.ID)
	}
}

// upstreamUserV110 mirrors upstream v1.1.0's User model (database/model.go at
// e9d5a93): merge_forward exists, the fork's media_filter does not.
type upstreamUserV110 struct {
	gorm.Model
	ChatID               int64 `gorm:"uniqueIndex;not null"`
	Silent               bool
	DefaultStorageID     uint
	DefaultDirID         uint
	ApplyRule            bool
	WatchNotify          bool
	MergeForward         bool
	FilenameStrategy     string
	FilenameTemplate     string
	ConflictStrategy     string
	Enabled              bool   `gorm:"not null;default:true"`
	StorageFilterIDsJSON string `gorm:"column:storage_filter_ids;type:text"`
	StorageFilterMode    string `gorm:"size:16;not null;default:blacklist"`
}

func (upstreamUserV110) TableName() string { return "users" }

// upstreamWatchChatV110 mirrors upstream v1.1.0's WatchChat: no fork columns,
// and the full unique index the fork later replaces with a partial one.
type upstreamWatchChatV110 struct {
	gorm.Model
	UserID        uint  `gorm:"uniqueIndex:idx_watch_user_chat"`
	ChatID        int64 `gorm:"uniqueIndex:idx_watch_user_chat"`
	MessageFilter string
}

func (upstreamWatchChatV110) TableName() string { return "watch_chats" }

// TestEnsureForkSchemaAdoptsUpstreamDB simulates a database created by stock
// upstream v1.1.0: schema rows 1 and 2, users.merge_forward present, but none
// of the fork tables, fork columns or partial indexes. migrate() sees version
// 2 as current and does nothing, so boot must repair the schema; otherwise
// EnsureWatchChatUniqueIndex and every dedup query fail at runtime.
func TestEnsureForkSchemaAdoptsUpstreamDB(t *testing.T) {
	restore := openTestDB(t)
	defer restore()
	ctx := context.Background()

	// The tables carry upstream v1.1.0's columns and GORM types exactly (a
	// hand-written DDL triggers GORM's table rebuild, which is not the
	// upgrade path under test); only the fork additions and ledger tables are
	// absent.
	if err := db.WithContext(ctx).AutoMigrate(
		&upstreamUserV110{},
		&upstreamWatchChatV110{},
		&Dir{},
		&Rule{},
		&Setting{},
		&StorageRecord{},
		&TaskRecord{},
		&TaskItemRecord{},
		&WebSession{},
		&BotWorker{},
		&TaskItemMetadata{},
	); err != nil {
		t.Fatalf("seed upstream tables: %v", err)
	}
	for _, stmt := range []string{
		`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at DATETIME NOT NULL)`,
		`INSERT INTO schema_migrations (version, applied_at) VALUES (1, '2026-01-01 00:00:00')`,
		`INSERT INTO schema_migrations (version, applied_at) VALUES (2, '2026-01-02 00:00:00')`,
	} {
		if err := db.WithContext(ctx).Exec(stmt).Error; err != nil {
			t.Fatalf("seed schema version (%s): %v", stmt, err)
		}
	}
	if err := db.WithContext(ctx).Create(&upstreamUserV110{ChatID: 777, Enabled: true}).Error; err != nil {
		t.Fatalf("seed upstream user: %v", err)
	}

	if err := migrate(ctx); err != nil {
		t.Fatalf("migrate upstream database: %v", err)
	}
	// Upstream's v2 stamp makes migrate() run only the renumbered v3 step;
	// the fork objects stay absent until the boot repair.
	var applied int
	if err := db.WithContext(ctx).Raw("SELECT COALESCE(MAX(version), 0) FROM schema_migrations").Scan(&applied).Error; err != nil || applied != CurrentSchemaVersion {
		t.Fatalf("upstream database version = %d (err=%v), want %d after migrate", applied, err, CurrentSchemaVersion)
	}
	if schemaObjectCount(t, ctx, "table", "saved_file_dedups") != 0 {
		t.Fatal("migrate() unexpectedly created fork tables; the repair path would go untested")
	}
	if err := EnsureForkSchema(ctx); err != nil {
		t.Fatalf("EnsureForkSchema: %v", err)
	}
	// Init runs the watch index ensure right after the repair; it must succeed.
	if err := EnsureWatchChatUniqueIndex(ctx); err != nil {
		t.Fatalf("EnsureWatchChatUniqueIndex after repair: %v", err)
	}

	for _, table := range []string{"saved_file_dedups", "telegram_saved_files"} {
		if schemaObjectCount(t, ctx, "table", table) != 1 {
			t.Errorf("fork table %s missing after repair", table)
		}
	}
	for _, idx := range []string{"idx_dedup_fileid", "idx_dedup_hash", "idx_dedup_chat"} {
		if schemaObjectCount(t, ctx, "index", idx) != 1 {
			t.Errorf("fork index %s missing after repair", idx)
		}
	}
	assertColumnExists(t, ctx, "users", "media_filter")
	for _, column := range []string{"media_type", "storage_id", "dir_path", "last_message_id"} {
		assertColumnExists(t, ctx, "watch_chats", column)
	}
	got, err := GetUserByChatID(ctx, 777)
	if err != nil {
		t.Fatalf("GetUserByChatID after repair: %v", err)
	}
	if got.ID == 0 {
		t.Fatal("repaired user has no ID")
	}
	// A second boot must be a cheap no-op, not a repair.
	if err := EnsureForkSchema(ctx); err != nil {
		t.Fatalf("EnsureForkSchema not idempotent: %v", err)
	}
	if forkSchemaMissing(ctx) {
		t.Fatal("fork schema still reports missing objects after repair; every boot would re-run it")
	}
	// The adoption replaces upstream's full unique index with the fork's
	// partial one (soft-deleted rows must not block a re-watch).
	if schemaObjectCount(t, ctx, "index", "idx_watch_user_chat") != 0 {
		t.Error("upstream full watch unique index survived adoption")
	}
	if schemaObjectCount(t, ctx, "index", "idx_watch_chats_user_chat_active") != 1 {
		t.Error("fork partial watch index missing after adoption")
	}
}
