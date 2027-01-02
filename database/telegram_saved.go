package database

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/charmbracelet/log"
	"gorm.io/gorm/clause"
)

// ErrTelegramSavedConflict reports that the exact path is already claimed for
// the storage, so a save must pick another name instead of writing twice.
var ErrTelegramSavedConflict = errors.New("telegram storage path already claimed")

// TelegramSavedFile indexes one file this bot has saved through a telegram
// storage; see model.go. Keyed by the storage's database ID — storages are
// identified by ID everywhere in v1, names are only a console label.
//
// The gorm uniqueIndex tag on the model covers (storage_id, storage_path):
// a plain unique index is correct here because neither key is ever empty.

// ClaimTelegramSaved atomically reserves storagePath for the storage with the
// given ID. The unique index decides the winner: a concurrent save of the same
// path gets ErrTelegramSavedConflict and resolves another name. Claiming
// before the upload is what keeps two saves from writing the same chat slot,
// and a claim that is never confirmed is released by the caller.
func ClaimTelegramSaved(ctx context.Context, storageID uint, storagePath string) error {
	if db == nil || storagePath == "" {
		return nil
	}
	row := TelegramSavedFile{StorageID: storageID, StoragePath: storagePath, CreatedAt: time.Now().UTC()}
	res := db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
	if res.Error != nil {
		return fmt.Errorf("failed to claim telegram storage path %s: %w", storagePath, res.Error)
	}
	if res.RowsAffected == 0 {
		return ErrTelegramSavedConflict
	}
	return nil
}

// ReleaseTelegramSaved drops a claim created by ClaimTelegramSaved for a save
// that never delivered its file.
func ReleaseTelegramSaved(ctx context.Context, storageID uint, storagePath string) error {
	if db == nil || storagePath == "" {
		return nil
	}
	if err := db.WithContext(ctx).
		Where("storage_id = ? AND storage_path = ?", storageID, storagePath).
		Delete(&TelegramSavedFile{}).Error; err != nil {
		return fmt.Errorf("failed to release telegram storage path %s: %w", storagePath, err)
	}
	return nil
}

// RecordTelegramSaved marks paths as saved through the storage with the
// given ID. Duplicate rows are ignored, so repeated recordings are safe.
func RecordTelegramSaved(ctx context.Context, storageID uint, paths ...string) error {
	if db == nil || len(paths) == 0 {
		return nil
	}
	rows := make([]TelegramSavedFile, 0, len(paths))
	for _, p := range paths {
		if p == "" {
			continue
		}
		rows = append(rows, TelegramSavedFile{StorageID: storageID, StoragePath: p, CreatedAt: time.Now().UTC()})
	}
	if len(rows) == 0 {
		return nil
	}
	if err := db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error; err != nil {
		log.FromContext(ctx).Warnf("Failed to record telegram saved files: %v", err)
		return err
	}
	return nil
}

// TelegramSavedExists reports whether the exact path was saved through the
// storage with the given ID before. A database failure is returned instead of
// being reported as "not saved": a silent false negative would let a
// conflict-skip or resend decision run on missing information.
func TelegramSavedExists(ctx context.Context, storageID uint, storagePath string) (bool, error) {
	if db == nil || storagePath == "" {
		return false, nil
	}
	var count int64
	if err := db.WithContext(ctx).Model(&TelegramSavedFile{}).
		Where("storage_id = ? AND storage_path = ?", storageID, storagePath).
		Limit(1).Count(&count).Error; err != nil {
		return false, fmt.Errorf("failed to query telegram saved files: %w", err)
	}
	return count > 0, nil
}

// PurgeTelegramSavedByStorage drops every saved-path row for the storage
// with the given ID, returning the number of rows removed. Mirrors
// PurgeDedupByStorage for the path-based ledger so a hand-cleared chat can
// be re-saved cleanly. The wipe is storage-wide on purpose (one telegram
// storage maps to one destination chat); it is owner-gated at the caller.
func PurgeTelegramSavedByStorage(ctx context.Context, storageID uint) (int64, error) {
	if db == nil {
		return 0, nil
	}
	res := db.WithContext(ctx).
		Where("storage_id = ?", storageID).
		Delete(&TelegramSavedFile{})
	if res.Error != nil {
		log.FromContext(ctx).Warnf("Failed to purge saved-file rows for storage %d: %v", storageID, res.Error)
		return 0, res.Error
	}
	return res.RowsAffected, nil
}
