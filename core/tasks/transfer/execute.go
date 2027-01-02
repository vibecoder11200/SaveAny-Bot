package transfer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"

	"github.com/charmbracelet/log"
	"github.com/krau/SaveAny-Bot/config"
	"github.com/krau/SaveAny-Bot/database"
	"github.com/krau/SaveAny-Bot/pkg/enums/ctxkey"
	"github.com/krau/SaveAny-Bot/pkg/taskevent"
	"github.com/krau/SaveAny-Bot/storage"
	"golang.org/x/sync/errgroup"
)

// Execute implements core.Executable.
func (t *Task) Execute(ctx context.Context) error {
	logger := log.FromContext(ctx).WithPrefix(fmt.Sprintf("transfer[%s]", t.ID))
	logger.Info("Starting transfer task")
	if t.Progress != nil {
		t.Progress.OnStart(ctx, t)
	}

	workers := config.C().Workers
	eg, gctx := errgroup.WithContext(ctx)
	eg.SetLimit(workers)

	for _, elem := range t.elems {
		eg.Go(func() error {
			t.processingMu.Lock()
			if t.processing[elem.ID] != nil {
				t.processingMu.Unlock()
				return fmt.Errorf("element with ID %s is already being processed", elem.ID)
			}
			t.processing[elem.ID] = &elem
			t.processingMu.Unlock()

			defer func() {
				t.processingMu.Lock()
				delete(t.processing, elem.ID)
				t.processingMu.Unlock()
			}()

			err := t.processElement(gctx, elem)
			if err != nil && (!t.IgnoreErrors || errors.Is(err, context.Canceled)) {
				return err
			}
			if err != nil {
				t.processingMu.Lock()
				t.failed[elem.ID] = err
				t.processingMu.Unlock()
				logger.Errorf("Failed to process file %s: %v", elem.FileInfo.Name, err)
			}
			return nil
		})
	}

	err := eg.Wait()
	if err != nil {
		logger.Errorf("Error during transfer processing: %v", err)
	} else {
		logger.Info("Transfer task completed successfully")
	}

	if t.Progress != nil {
		t.Progress.OnDone(ctx, t, err)
	}
	return err
}

func (t *Task) processElement(ctx context.Context, elem TaskElement) error {
	logger := log.FromContext(ctx).WithPrefix(fmt.Sprintf("file[%s]", elem.FileInfo.Name))

	readableStorage, ok := elem.SourceStorage.(storage.StorageReadable)
	if !ok {
		return fmt.Errorf("source storage %s does not support reading", elem.SourceStorage.Name())
	}

	logger.Info("Opening file from source storage")
	reader, size, err := readableStorage.OpenFile(ctx, elem.SourcePath)
	if err != nil {
		return fmt.Errorf("failed to open file: %w", err)
	}
	defer reader.Close()

	storagePath := path.Join(elem.TargetPath, elem.FileInfo.Name)

	ctx = context.WithValue(ctx, ctxkey.ContentLength, size)

	stream := config.C().Stream
	if stream {
		if noStream, ok := elem.TargetStorage.(storage.StorageCannotStream); ok {
			// A streamed save cannot be replayed: the backend would have to
			// ask the reader to start over after a failure it can no longer
			// see. Stage on disk instead of pretending to stream.
			logger.Infof("Target storage cannot stream (%s), staging the file on disk", noStream.CannotStream())
			stream = false
		}
	}

	if stream {
		// Streamed transfer has no local file to hash and the element carries
		// no Telegram file id, so there is nothing a dedup row could key on.
		// The saved path is still reported, because a backend may have
		// resolved a conflict and stored the file under another name.
		savedPath, err := storage.SaveWithPath(ctx, elem.TargetStorage, reader, storagePath)
		if err != nil {
			return fmt.Errorf("failed to upload file to storage: %w", err)
		}
		logger.Infof("Streamed upload stored as %s", savedPath)
	} else {
		logger.Info("Downloading to temporary file for ReadSeeker support")
		tempFile, err := t.downloadToTemp(reader, elem.FileInfo.Name)
		if err != nil {
			return fmt.Errorf("failed to download to temp: %w", err)
		}
		defer os.Remove(tempFile.Name())
		defer tempFile.Close()

		if _, err := tempFile.Seek(0, io.SeekStart); err != nil {
			return fmt.Errorf("failed to seek temp file: %w", err)
		}

		// Hash-only dedup against the TARGET storage: a transfer is a save
		// there like any other, so identical content already on the target
		// skips the copy.
		targetID := storage.ID(elem.TargetStorage)
		skip, uploadHash := database.DedupSkipByHash(ctx, logger, t.DedupScope(), targetID, tempFile.Name(), storagePath)
		if skip {
			logger.Infof("dedup skip: %s already saved", elem.FileInfo.Name)
			t.markSkipped(elem.ID)
		} else {
			logger.Infof("Uploading file to storage (size: %d bytes)", size)
			savedPath, err := storage.SaveWithPath(ctx, elem.TargetStorage, tempFile, storagePath)
			if err != nil {
				return fmt.Errorf("failed to upload file to storage: %w", err)
			}
			database.RecordDedupAfterUpload(ctx, logger, t.DedupScope(), targetID, "", uploadHash, size, savedPath)
		}
	}

	t.uploaded.Add(size)
	if t.Progress != nil {
		t.Progress.OnProgress(ctx, t)
	}
	taskevent.Emit(ctx, taskevent.Event{
		TaskID:          t.ID,
		Phase:           taskevent.PhaseProgress,
		TotalBytes:      t.totalSize,
		DownloadedBytes: t.uploaded.Load(),
	})

	logger.Info("File uploaded successfully")
	return nil
}

func (t *Task) downloadToTemp(reader io.Reader, filename string) (*os.File, error) {
	tempDir := config.C().Temp.BasePath
	if tempDir == "" {
		tempDir = os.TempDir()
	}

	tempFile, err := os.CreateTemp(tempDir, filepath.Base(filename)+"-*.tmp")
	if err != nil {
		return nil, fmt.Errorf("failed to create temp file: %w", err)
	}

	if _, err := io.Copy(tempFile, reader); err != nil {
		tempFile.Close()
		os.Remove(tempFile.Name())
		return nil, fmt.Errorf("failed to copy to temp file: %w", err)
	}

	return tempFile, nil
}
