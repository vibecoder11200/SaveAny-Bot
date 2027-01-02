package database

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/log"
	"gorm.io/gorm"
)

// appliedSchemaVersion returns the highest migration this database has
// recorded, or 0 when the schema_migrations table does not exist yet.
func appliedSchemaVersion(ctx context.Context) (int, error) {
	var applied int
	err := db.WithContext(ctx).Raw("SELECT COALESCE(MAX(version), 0) FROM schema_migrations").Scan(&applied).Error
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return 0, nil
		}
		return 0, fmt.Errorf("read schema version: %w", err)
	}
	return applied, nil
}

// snapshotPath names the copy taken before the database moves away from
// schemaVersion, next to the live file.
func snapshotPath(dbFile string, schemaVersion int) string {
	return fmt.Sprintf("%s.pre-v%d", dbFile, schemaVersion)
}

// VerifySnapshot opens a snapshot and runs SQLite's integrity check. A file
// that is missing, unreadable or corrupt fails: a snapshot that cannot be
// restored is not a rollback path.
func VerifySnapshot(path string) error {
	handle, err := gorm.Open(GetDialect(path), &gorm.Config{})
	if err != nil {
		return fmt.Errorf("open snapshot %s: %w", path, err)
	}
	sqlDB, err := handle.DB()
	if err != nil {
		return fmt.Errorf("open snapshot %s: %w", path, err)
	}
	defer sqlDB.Close()
	var result string
	if err := handle.Raw("PRAGMA integrity_check").Scan(&result).Error; err != nil {
		return fmt.Errorf("integrity check %s: %w", path, err)
	}
	if result != "ok" {
		return fmt.Errorf("integrity check %s: %s", path, result)
	}
	return nil
}

// SnapshotForUpgrade copies the live database to <path>.pre-v<schema> and
// verifies the copy. It is idempotent: an existing, intact snapshot for the
// same schema version is reused. Every caller must treat an error as a stop
// signal — a schema migration cannot be undone by reinstalling the old binary,
// so this snapshot is the only rollback path.
func SnapshotForUpgrade(ctx context.Context) (string, error) {
	if dbPath == "" {
		return "", fmt.Errorf("database path is unknown; refusing to upgrade without a snapshot")
	}
	schema, err := appliedSchemaVersion(ctx)
	if err != nil {
		return "", err
	}
	if schema <= 0 {
		// Nothing has been migrated yet, so there is no schema to copy.
		return "", nil
	}
	target := snapshotPath(dbPath, schema)
	if _, statErr := os.Stat(target); statErr == nil {
		if verifyErr := VerifySnapshot(target); verifyErr == nil {
			return target, nil
		}
		log.FromContext(ctx).Warnf("Existing snapshot %s is unusable; writing it again", target)
		if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
			return "", fmt.Errorf("remove unusable snapshot %s: %w", target, err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return "", fmt.Errorf("create snapshot directory: %w", err)
	}
	// VACUUM INTO writes a consistent copy without blocking readers and
	// without needing the application to know the storage layout.
	statement := fmt.Sprintf("VACUUM INTO '%s'", strings.ReplaceAll(target, "'", "''"))
	if err := db.WithContext(ctx).Exec(statement).Error; err != nil {
		return "", fmt.Errorf("write snapshot %s: %w", target, err)
	}
	if err := os.Chmod(target, 0o600); err != nil {
		log.FromContext(ctx).Warnf("Failed to restrict snapshot permissions: %v", err)
	}
	if err := VerifySnapshot(target); err != nil {
		return "", err
	}
	log.FromContext(ctx).Infof("Database snapshot written to %s", target)
	return target, nil
}

// snapshotBeforeMigration writes the pre-migration snapshot when a schema
// change is actually pending, so a fresh or current database pays nothing.
func snapshotBeforeMigration(ctx context.Context) error {
	applied, err := appliedSchemaVersion(ctx)
	if err != nil {
		return err
	}
	if applied == 0 || applied >= CurrentSchemaVersion {
		return nil
	}
	snapshot, err := SnapshotForUpgrade(ctx)
	if err != nil {
		return err
	}
	if snapshot == "" {
		return fmt.Errorf("schema version %d needs a migration but no snapshot was written", applied)
	}
	return nil
}
