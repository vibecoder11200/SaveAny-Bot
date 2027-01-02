package s3

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"github.com/charmbracelet/log"
	"github.com/krau/SaveAny-Bot/common/utils/fsutil"
	storconfig "github.com/krau/SaveAny-Bot/config/storage"
	"github.com/krau/SaveAny-Bot/database"
	"github.com/krau/SaveAny-Bot/pkg/enums/ctxkey"
	storenum "github.com/krau/SaveAny-Bot/pkg/enums/storage"
	"github.com/krau/SaveAny-Bot/pkg/s3"
	"github.com/krau/SaveAny-Bot/pkg/storagetypes"
)

type S3 struct {
	config storconfig.S3StorageConfig
	client *s3.Client
	logger *log.Logger
}

func (m *S3) Init(ctx context.Context, cfg storconfig.StorageConfig) error {
	s3cfg, ok := cfg.(*storconfig.S3StorageConfig)
	if !ok {
		return fmt.Errorf("failed to cast s3 config")
	}
	if err := s3cfg.Validate(); err != nil {
		return err
	}
	m.config = *s3cfg
	m.logger = log.FromContext(ctx).WithPrefix(fmt.Sprintf("s3[%s]", m.config.Name))
	client, err := s3.NewClient(&s3.Config{
		Endpoint:        m.config.Endpoint,
		Region:          m.config.Region,
		AccessKeyID:     m.config.AccessKeyID,
		SecretAccessKey: m.config.SecretAccessKey,
		BucketName:      m.config.BucketName,
		PathStyle:       !m.config.VirtualHost,
	})
	if err != nil {
		return fmt.Errorf("failed to create s3 client: %w", err)
	}
	m.client = client

	if err := m.client.HeadBucket(ctx); err != nil {
		return fmt.Errorf("bucket %s not accessible: %w", m.config.BucketName, err)
	}
	return nil
}

// Test verifies that the bucket is still reachable with the configured
// credentials. Init performs the same check once; a connection test may run
// long after that, so it asks again instead of trusting the boot state.
func (m *S3) Test(ctx context.Context) error {
	if err := m.client.HeadBucket(ctx); err != nil {
		return fmt.Errorf("s3 bucket %s is not accessible: %w", m.config.BucketName, err)
	}
	return nil
}

func (m *S3) Type() storenum.StorageType {
	return storenum.S3
}

func (m *S3) Name() string {
	return m.config.Name
}

func (m *S3) JoinStoragePath(p string) (string, error) {
	return storagetypes.SecureJoin(m.config.BasePath, p)
}

func (m *S3) Save(ctx context.Context, r io.Reader, storagePath string) error {
	_, err := m.SaveWithPath(ctx, r, storagePath)
	return err
}

// SaveWithPath uploads a reader and reports the key it actually wrote. A
// conditional create that loses the race to another writer moves on to the
// next candidate instead of failing the task, so two saves of the same name
// both keep their bytes.
func (m *S3) SaveWithPath(ctx context.Context, r io.Reader, storagePath string) (string, error) {
	m.logger.Infof("Saving file from reader to %s", storagePath)
	relative, err := storagetypes.SecureJoin("", storagePath)
	if err != nil {
		return "", err
	}
	overwrite, _ := ctx.Value(ctxkey.OverwriteExisting).(bool)
	candidate := relative
	if !overwrite {
		candidate, err = m.uniqueKey(ctx, relative)
		if err != nil {
			return "", err
		}
	}

	size := int64(-1)
	if length := ctx.Value(ctxkey.ContentLength); length != nil {
		if l, ok := length.(int64); ok && l > 0 {
			size = l
		}
	}

	for attempt := 0; ; attempt++ {
		key, err := m.JoinStoragePath(candidate)
		if err != nil {
			return "", err
		}
		if overwrite {
			err = m.client.Put(ctx, key, r, size)
		} else {
			err = m.client.PutIfAbsent(ctx, key, r, size)
		}
		if err == nil {
			return candidate, nil
		}
		if overwrite || !errors.Is(err, storagetypes.ErrAlreadyExists) {
			return "", fmt.Errorf("failed to upload file to S3: %w", err)
		}
		// The key is taken. Only a rewindable reader can be sent again.
		seeker, seekable := r.(io.Seeker)
		if !seekable || attempt >= maxCandidateAttempts {
			return "", fmt.Errorf("failed to upload file to S3: %w", err)
		}
		if _, serr := seeker.Seek(0, io.SeekStart); serr != nil {
			return "", fmt.Errorf("failed to rewind reader for the next S3 candidate: %w", serr)
		}
		candidate, err = m.uniqueKey(ctx, relative)
		if err != nil {
			return "", err
		}
	}
}

// maxCandidateAttempts bounds how many keys one save probes after losing
// conditional creates to concurrent writers.
const maxCandidateAttempts = 10

// uniqueKey resolves the next free key for a storage path relative to the
// configured base, skipping every key that already exists.
func (m *S3) uniqueKey(ctx context.Context, relative string) (string, error) {
	return fsutil.UniquePath("", relative, func(c string) (bool, error) {
		key, err := m.JoinStoragePath(c)
		if err != nil {
			return false, err
		}
		return m.existsKey(ctx, key)
	}, maxCandidateAttempts)
}

func (m *S3) Exists(ctx context.Context, storagePath string) (bool, error) {
	m.logger.Debugf("Checking if file exists at %s", storagePath)

	key, err := m.JoinStoragePath(storagePath)
	if err != nil {
		return false, err
	}
	return m.existsKey(ctx, key)
}

func (m *S3) existsKey(ctx context.Context, key string) (bool, error) {
	return m.client.Exists(ctx, key)
}

// Stat implements StorageStatter.
func (m *S3) Stat(ctx context.Context, storagePath string) (storagetypes.FileInfo, error) {
	relative, err := storagetypes.SecureJoin("", storagePath)
	if err != nil {
		return storagetypes.FileInfo{}, err
	}
	key, err := m.JoinStoragePath(relative)
	if err != nil {
		return storagetypes.FileInfo{}, err
	}
	info, err := m.client.HeadObject(ctx, key)
	if err != nil {
		return storagetypes.FileInfo{}, err
	}
	return storagetypes.FileInfo{
		Name:    path.Base(relative),
		Path:    relative,
		Size:    info.Size,
		IsDir:   false,
		ModTime: info.ModTime,
	}, nil
}

// Delete implements StorageDeleter. S3 has no prefix delete, so the only thing
// to refuse is a key that names a folder marker.
func (m *S3) Delete(ctx context.Context, storagePath string) error {
	relative, err := storagetypes.SecureJoin("", storagePath)
	if err != nil {
		return err
	}
	if relative == "" || strings.HasSuffix(storagePath, "/") {
		return fmt.Errorf("%w: %s", storagetypes.ErrDirectory, storagePath)
	}
	key, err := m.JoinStoragePath(relative)
	if err != nil {
		return err
	}
	m.logger.Infof("Deleting %s", relative)
	return m.client.DeleteObject(ctx, key)
}

// Copy implements StorageCopier with a server-side copy.
func (m *S3) Copy(ctx context.Context, sourcePath, targetPath string, overwrite bool) (string, error) {
	source, err := storagetypes.SecureJoin("", sourcePath)
	if err != nil {
		return "", err
	}
	target, err := storagetypes.SecureJoin("", targetPath)
	if err != nil {
		return "", err
	}
	if source == "" || target == "" {
		return "", fmt.Errorf("s3: copy needs a source and a target path")
	}
	if source == target {
		return target, nil
	}
	sourceKey, err := m.JoinStoragePath(source)
	if err != nil {
		return "", err
	}
	targetKey, err := m.JoinStoragePath(target)
	if err != nil {
		return "", err
	}
	if _, err := m.client.HeadObject(ctx, sourceKey); err != nil {
		return "", err
	}
	if err := m.client.CopyObject(ctx, sourceKey, targetKey, !overwrite); err != nil {
		if errors.Is(err, storagetypes.ErrAlreadyExists) {
			return "", fmt.Errorf("%w: %s", storagetypes.ErrAlreadyExists, targetPath)
		}
		return "", err
	}
	return target, nil
}

// Move implements StorageMover as a copy followed by a delete, because S3 has
// no atomic move. The intent row written before the copy and cleared after the
// delete is what makes an interrupted move recoverable.
func (m *S3) Move(ctx context.Context, sourcePath, targetPath string, overwrite bool) (string, error) {
	source, err := storagetypes.SecureJoin("", sourcePath)
	if err != nil {
		return "", err
	}
	target, err := storagetypes.SecureJoin("", targetPath)
	if err != nil {
		return "", err
	}
	if source == target {
		return target, nil
	}
	storageID := m.config.GetID()
	if storageID == 0 {
		return "", storagetypes.ErrStorageIDUnbound
	}
	if err := database.RecordFileMoveIntent(ctx, storageID, source, target, overwrite); err != nil {
		return "", err
	}
	if _, err := m.Copy(ctx, source, target, overwrite); err != nil {
		if clearErr := database.ClearFileMoveIntent(ctx, storageID, source); clearErr != nil {
			m.logger.Warnf("Failed to clear move intent after a failed copy: %v", clearErr)
		}
		return "", err
	}
	sourceKey, err := m.JoinStoragePath(source)
	if err != nil {
		return "", err
	}
	if err := m.client.DeleteObject(ctx, sourceKey); err != nil {
		// The intent stays: the object exists twice and ResumeMoves finishes
		// the delete once the backend is reachable again.
		return "", err
	}
	if err := database.ClearFileMoveIntent(ctx, storageID, source); err != nil {
		m.logger.Warnf("Failed to clear move intent for %s: %v", source, err)
	}
	return target, nil
}

// ResumeMoves finishes the moves a crash interrupted.
func (m *S3) ResumeMoves(ctx context.Context) error {
	storageID := m.config.GetID()
	if storageID == 0 {
		return nil
	}
	intents, err := database.ListFileMoveIntents(ctx, storageID)
	if err != nil {
		return err
	}
	for _, intent := range intents {
		m.resumeMove(ctx, intent)
	}
	return nil
}

// resumeMove finishes one interrupted move. The source and target sizes decide
// whether the copy landed: a copy preserves the object size, so equal sizes mean
// the target is our object and the source can be removed. A target of another
// size was written by someone else, and the move is abandoned rather than
// deleting the source.
func (m *S3) resumeMove(ctx context.Context, intent database.FileMoveIntent) {
	sourceKey, err := m.JoinStoragePath(intent.SourcePath)
	if err != nil {
		m.logger.Warnf("Dropping move intent %s: %v", intent.SourcePath, err)
		m.clearMoveIntent(ctx, intent)
		return
	}
	targetKey, err := m.JoinStoragePath(intent.TargetPath)
	if err != nil {
		m.logger.Warnf("Dropping move intent %s: %v", intent.SourcePath, err)
		m.clearMoveIntent(ctx, intent)
		return
	}
	sourceInfo, sourceErr := m.client.HeadObject(ctx, sourceKey)
	targetInfo, targetErr := m.client.HeadObject(ctx, targetKey)
	switch {
	case errors.Is(sourceErr, os.ErrNotExist) && errors.Is(targetErr, os.ErrNotExist):
		m.clearMoveIntent(ctx, intent)
	case errors.Is(sourceErr, os.ErrNotExist):
		// Already moved.
		m.logger.Infof("Move %s -> %s had already completed", intent.SourcePath, intent.TargetPath)
		m.clearMoveIntent(ctx, intent)
	case sourceErr != nil:
		m.logger.Warnf("Cannot resume move %s: %v", intent.SourcePath, sourceErr)
	case errors.Is(targetErr, os.ErrNotExist):
		// The copy never landed; finish the whole move.
		if _, err := m.Copy(ctx, intent.SourcePath, intent.TargetPath, intent.Overwrite); err != nil {
			m.logger.Warnf("Failed to resume move %s -> %s: %v", intent.SourcePath, intent.TargetPath, err)
			return
		}
		if err := m.client.DeleteObject(ctx, sourceKey); err != nil {
			m.logger.Warnf("Failed to remove the source of move %s: %v", intent.SourcePath, err)
			return
		}
		m.clearMoveIntent(ctx, intent)
	case targetErr != nil:
		m.logger.Warnf("Cannot resume move %s: %v", intent.SourcePath, targetErr)
	case targetInfo.Size != sourceInfo.Size:
		m.logger.Warnf("Leaving move %s unfinished: %s holds a different object", intent.SourcePath, intent.TargetPath)
		m.clearMoveIntent(ctx, intent)
	default:
		if err := m.client.DeleteObject(ctx, sourceKey); err != nil {
			m.logger.Warnf("Failed to remove the source of move %s: %v", intent.SourcePath, err)
			return
		}
		m.clearMoveIntent(ctx, intent)
	}
}

func (m *S3) clearMoveIntent(ctx context.Context, intent database.FileMoveIntent) {
	if err := database.ClearFileMoveIntent(ctx, intent.StorageID, intent.SourcePath); err != nil {
		m.logger.Warnf("Failed to clear move intent for %s: %v", intent.SourcePath, err)
	}
}

// Close releases the idle keep-alive connections held by the client.
func (m *S3) Close() {
	if m.client != nil {
		m.client.CloseIdleConnections()
	}
}
