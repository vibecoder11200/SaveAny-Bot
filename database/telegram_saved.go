package database

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
	"time"

	"github.com/charmbracelet/log"
	"gorm.io/gorm"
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

// SaveTelegramSent upserts the mapping of one delivered path. A re-save of the
// same path rewrites the row instead of colliding with the claim it already
// holds, which is what keeps copy and move honest.
func SaveTelegramSent(
	ctx context.Context,
	storageID uint,
	storagePath string,
	chatID, messageID int64,
	groupID uint,
	size int64,
	clientKind string,
) error {
	if db == nil || storagePath == "" {
		return nil
	}
	if storageID == 0 {
		return fmt.Errorf("cannot record a telegram message mapping without a storage id")
	}
	row := TelegramSavedFile{
		StorageID:   storageID,
		StoragePath: storagePath,
		ChatID:      chatID,
		MessageID:   messageID,
		GroupID:     groupID,
		Size:        size,
		ClientKind:  clientKind,
		Mapped:      messageID != 0,
		CreatedAt:   time.Now().UTC(),
	}
	if err := db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "storage_id"}, {Name: "storage_path"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"chat_id", "message_id", "group_id", "size", "client_kind", "mapped", "created_at",
		}),
	}).Create(&row).Error; err != nil {
		return fmt.Errorf("failed to record telegram message mapping for %s: %w", storagePath, err)
	}
	return nil
}

// GetTelegramSaved returns the ledger row for one path, or os.ErrNotExist.
func GetTelegramSaved(ctx context.Context, storageID uint, storagePath string) (*TelegramSavedFile, error) {
	if db == nil {
		return nil, os.ErrNotExist
	}
	var row TelegramSavedFile
	err := db.WithContext(ctx).
		Where("storage_id = ? AND storage_path = ?", storageID, storagePath).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, os.ErrNotExist
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read telegram saved file %s: %w", storagePath, err)
	}
	return &row, nil
}

// ListTelegramSaved pages the ledger rows under a directory prefix. The prefix
// match uses substr rather than LIKE so a wildcard in a filename cannot widen
// the query.
func ListTelegramSaved(ctx context.Context, storageID uint, dirPath string, limit, offset int) ([]TelegramSavedFile, int64, error) {
	if db == nil {
		return nil, 0, nil
	}
	dirPath = strings.Trim(path.Clean(dirPath), "/")
	if dirPath == "." {
		dirPath = ""
	}
	prefix := ""
	if dirPath != "" {
		prefix = dirPath + "/"
	}
	query := db.WithContext(ctx).Model(&TelegramSavedFile{}).Where("storage_id = ?", storageID)
	if prefix != "" {
		query = query.Where("substr(storage_path, 1, ?) = ?", len(prefix), prefix)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("failed to count telegram saved files: %w", err)
	}
	if limit <= 0 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}
	var rows []TelegramSavedFile
	if err := query.Order("storage_path ASC").Limit(limit).Offset(offset).Find(&rows).Error; err != nil {
		return nil, 0, fmt.Errorf("failed to list telegram saved files: %w", err)
	}
	return rows, total, nil
}

// DeleteTelegramSavedPath removes one ledger row and the group item that pointed
// at the same path. Only that path is touched: an album sibling keeps its row,
// so deleting one item can never hide the others.
func DeleteTelegramSavedPath(ctx context.Context, storageID uint, storagePath string) error {
	if db == nil {
		return nil
	}
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("storage_id = ? AND storage_path = ?", storageID, storagePath).
			Delete(&TelegramSavedFile{}).Error; err != nil {
			return fmt.Errorf("failed to delete telegram saved file %s: %w", storagePath, err)
		}
		if err := tx.Where("storage_id = ? AND storage_path = ?", storageID, storagePath).
			Delete(&TelegramMediaGroupItem{}).Error; err != nil {
			return fmt.Errorf("failed to delete telegram group item %s: %w", storagePath, err)
		}
		return nil
	})
}

// CreateTelegramMediaGroup stores one album send: the message ids in delivery
// order and, when they are known, the path each one holds.
func CreateTelegramMediaGroup(ctx context.Context, storageID uint, chatID int64, messageIDs []int64, paths []string) (uint, error) {
	if db == nil || len(messageIDs) == 0 {
		return 0, nil
	}
	encoded, err := json.Marshal(messageIDs)
	if err != nil {
		return 0, fmt.Errorf("failed to encode media group message ids: %w", err)
	}
	group := TelegramMediaGroup{
		StorageID:  storageID,
		ChatID:     chatID,
		MessageIDs: string(encoded),
		CreatedAt:  time.Now().UTC(),
	}
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&group).Error; err != nil {
			return err
		}
		for position, messageID := range messageIDs {
			if position >= len(paths) || paths[position] == "" {
				continue
			}
			item := TelegramMediaGroupItem{
				GroupID:     group.ID,
				StorageID:   storageID,
				StoragePath: paths[position],
				MessageID:   messageID,
				Position:    position,
			}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&item).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("failed to record telegram media group: %w", err)
	}
	return group.ID, nil
}
