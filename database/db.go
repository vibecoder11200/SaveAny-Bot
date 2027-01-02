package database

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/charmbracelet/log"
	"gorm.io/gorm"
	glogger "gorm.io/gorm/logger"
)

var db *gorm.DB

// dbPath records the database file path handed to Init; DBPath reports it
// for ops readouts (/status). Empty until Init ran.
var dbPath string

// DBPath returns the on-disk path of the SQLite database.
func DBPath() string { return dbPath }

// DB exposes the handle for tests and one-off administrative tooling; call
// Init first. Nil until then.
func DB() *gorm.DB {
	return db
}

func Init(ctx context.Context, path string) {
	dbPath = path
	logger := log.FromContext(ctx)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		logger.Fatalf("Failed to create data directory: %v", err)
	}
	var err error
	db, err = gorm.Open(GetDialect(path), &gorm.Config{
		Logger: glogger.New(logger, glogger.Config{
			Colorful:                  true,
			SlowThreshold:             time.Second * 5,
			LogLevel:                  glogger.Error,
			IgnoreRecordNotFoundError: true,
			ParameterizedQueries:      true,
		}),
		PrepareStmt: true,
	})
	if err != nil {
		logger.Fatalf("Failed to open database: %v", err)
	}
	if sqlDB, err := db.DB(); err == nil {
		// SQLite allows exactly one writer. With GORM's default unlimited
		// pool, concurrent read transactions upgrading to writes (cursor
		// touches, dedup inserts during a watch catch-up burst) surface
		// SQLITE_BUSY mid-transaction, which busy_timeout does not retry.
		// One pooled connection serializes access deterministically.
		sqlDB.SetMaxOpenConns(1)
		sqlDB.SetMaxIdleConns(1)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		logger.Warnf("Failed to restrict database permissions: %v", err)
	}
	logger.Debug("Database connected")
	// A schema migration cannot be undone by reinstalling the old binary, so
	// the copy taken here is the rollback path. Refuse to migrate without it.
	if err := snapshotBeforeMigration(ctx); err != nil {
		logger.Fatalf("Refusing to migrate without a database snapshot: %v", err)
	}
	if err := migrate(ctx); err != nil {
		logger.Fatalf("Database migration failed: %v", err)
	}
	if err := EnsureForkSchema(ctx); err != nil {
		logger.Fatalf("Failed to ensure the fork schema: %v", err)
	}
	if err := EnsureWatchChatUniqueIndex(ctx); err != nil {
		logger.Fatalf("Failed to ensure the watch unique index: %v", err)
	}
	logger.Info("Database initialized")
}

// forkSchemaMissing reports whether any fork table, column or partial index is
// absent. Split out of EnsureForkSchema so tests can assert that the repair
// really closes the gap.
func forkSchemaMissing(ctx context.Context) bool {
	m := db.WithContext(ctx).Migrator()
	return !m.HasTable(&SavedFileDedup{}) ||
		!m.HasTable(&TelegramSavedFile{}) ||
		!m.HasTable(&TelegramMediaGroup{}) ||
		!m.HasTable(&TelegramMediaGroupItem{}) ||
		!m.HasTable(&FileMoveIntent{}) ||
		!m.HasColumn(&User{}, "MediaFilter") ||
		!m.HasColumn(&TaskRecord{}, "OwnerUserID") ||
		!m.HasColumn(&TelegramSavedFile{}, "MessageID") ||
		!m.HasColumn(&TelegramSavedFile{}, "Mapped") ||
		!m.HasColumn(&WatchChat{}, "MediaType") ||
		!m.HasColumn(&WatchChat{}, "StorageID") ||
		!m.HasColumn(&WatchChat{}, "DirPath") ||
		!m.HasColumn(&WatchChat{}, "LastMessageID") ||
		!m.HasIndex(&SavedFileDedup{}, "idx_dedup_fileid") ||
		!m.HasIndex(&SavedFileDedup{}, "idx_dedup_hash") ||
		!m.HasIndex(&SavedFileDedup{}, "idx_dedup_chat")
}

// EnsureForkSchema repairs a database created by upstream's schema ladder
// before this fork's objects existed. Upstream v1.1.0 claims schema version 2
// for users.merge_forward, while the fork claimed version 2 first; a database
// stamped by upstream therefore reports a version the fork's migrate() treats
// as applied and would reach EnsureWatchChatUniqueIndex without the fork
// tables, columns or partial indexes. Each repair step is idempotent, so on a
// current fork database this is a no-op.
func EnsureForkSchema(ctx context.Context) error {
	if !forkSchemaMissing(ctx) {
		return nil
	}
	log.FromContext(ctx).Warn("Database is missing fork schema objects; repairing")
	if err := Transaction(ctx, forkTables); err != nil {
		return fmt.Errorf("ensure fork schema: %w", err)
	}
	// Repair is only useful if it closed the gap; reporting success on a
	// database that is still missing columns would hide an unbootable schema
	// until the first task write.
	if forkSchemaMissing(ctx) {
		return fmt.Errorf("fork schema is still incomplete after repair; the database cannot be used safely")
	}
	return nil
}

func Close() error {
	if db == nil {
		return nil
	}
	sqlDB, err := db.DB()
	if err != nil {
		return fmt.Errorf("failed to get sql db: %w", err)
	}
	return sqlDB.Close()
}

func Transaction(ctx context.Context, fn func(tx *gorm.DB) error) error {
	return db.WithContext(ctx).Transaction(fn)
}
