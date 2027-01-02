package database

import (
	"context"
	"fmt"
	"time"

	"github.com/charmbracelet/log"
	"gorm.io/gorm/clause"
)

// FileMoveIntent records a move that has been started but not finished. S3,
// Rclone and Telegram cannot move atomically: they copy to the target and then
// delete the source, so a crash between the two would leave the object twice
// and the task unknown. The row is written before the copy and cleared after
// the delete; boot finishes whatever is left.
type FileMoveIntent struct {
	ID         uint   `gorm:"primaryKey"`
	StorageID  uint   `gorm:"uniqueIndex:idx_file_move_intent"`
	SourcePath string `gorm:"uniqueIndex:idx_file_move_intent"`
	TargetPath string
	Overwrite  bool
	CreatedAt  time.Time
}

func (FileMoveIntent) TableName() string { return "file_move_intents" }

// RecordFileMoveIntent persists a pending move. Repeating the same move updates
// the existing row instead of failing, so a retried request is idempotent.
func RecordFileMoveIntent(ctx context.Context, storageID uint, sourcePath, targetPath string, overwrite bool) error {
	if db == nil {
		return nil
	}
	if storageID == 0 {
		return fmt.Errorf("cannot record a move intent without a storage id")
	}
	row := FileMoveIntent{
		StorageID:  storageID,
		SourcePath: sourcePath,
		TargetPath: targetPath,
		Overwrite:  overwrite,
		CreatedAt:  time.Now().UTC(),
	}
	if err := db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "storage_id"}, {Name: "source_path"}},
		DoUpdates: clause.AssignmentColumns([]string{"target_path", "overwrite", "created_at"}),
	}).Create(&row).Error; err != nil {
		return fmt.Errorf("failed to record move intent %s -> %s: %w", sourcePath, targetPath, err)
	}
	return nil
}

// ClearFileMoveIntent removes the intent for a completed move.
func ClearFileMoveIntent(ctx context.Context, storageID uint, sourcePath string) error {
	if db == nil || storageID == 0 {
		return nil
	}
	if err := db.WithContext(ctx).
		Where("storage_id = ? AND source_path = ?", storageID, sourcePath).
		Delete(&FileMoveIntent{}).Error; err != nil {
		return fmt.Errorf("failed to clear move intent for %s: %w", sourcePath, err)
	}
	return nil
}

// ListFileMoveIntents returns the pending moves recorded for one storage.
func ListFileMoveIntents(ctx context.Context, storageID uint) ([]FileMoveIntent, error) {
	if db == nil || storageID == 0 {
		return nil, nil
	}
	var intents []FileMoveIntent
	if err := db.WithContext(ctx).
		Where("storage_id = ?", storageID).
		Order("id ASC").
		Find(&intents).Error; err != nil {
		return nil, fmt.Errorf("failed to list move intents: %w", err)
	}
	return intents, nil
}

// PurgeFileMoveIntentsByStorage drops the intents of a storage, used when the
// storage is deleted so the table cannot accumulate orphan rows.
func PurgeFileMoveIntentsByStorage(ctx context.Context, storageID uint) (int64, error) {
	if db == nil || storageID == 0 {
		return 0, nil
	}
	res := db.WithContext(ctx).Where("storage_id = ?", storageID).Delete(&FileMoveIntent{})
	if res.Error != nil {
		log.FromContext(ctx).Warnf("Failed to purge move intents for storage %d: %v", storageID, res.Error)
		return 0, res.Error
	}
	return res.RowsAffected, nil
}
