package rclone

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/log"
	config "github.com/krau/SaveAny-Bot/config/storage"
	"github.com/krau/SaveAny-Bot/database"
	"github.com/krau/SaveAny-Bot/pkg/enums/ctxkey"
	storenum "github.com/krau/SaveAny-Bot/pkg/enums/storage"
	"github.com/krau/SaveAny-Bot/pkg/storagetypes"
	"github.com/rs/xid"
)

type Rclone struct {
	config config.RcloneStorageConfig
	logger *log.Logger
	// publishMu serializes the candidate re-check and publish move, so two
	// saves in this process cannot both claim the same name.
	publishMu sync.Mutex
}

func (r *Rclone) Init(ctx context.Context, cfg config.StorageConfig) error {
	rcloneConfig, ok := cfg.(*config.RcloneStorageConfig)
	if !ok {
		return fmt.Errorf("failed to cast rclone config")
	}
	if err := rcloneConfig.Validate(); err != nil {
		return err
	}
	r.config = *rcloneConfig
	r.logger = log.FromContext(ctx).WithPrefix(fmt.Sprintf("rclone[%s]", r.config.Name))

	if _, err := exec.LookPath("rclone"); err != nil {
		return ErrRcloneNotFound
	}

	args := r.buildBaseArgs()
	args = append(args, "listremotes")
	cmd := exec.CommandContext(ctx, "rclone", args...)
	output, err := cmd.Output()
	if err != nil {
		r.logger.Errorf("Failed to list remotes: %v", err)
		return fmt.Errorf("failed to verify rclone: %w", err)
	}

	remoteName := strings.TrimSuffix(r.config.Remote, ":")

	found := false
	scanner := bufio.NewScanner(bytes.NewReader(output))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		line = strings.TrimSuffix(line, ":")
		if line == remoteName {
			found = true
			break
		}
	}

	if !found {
		r.logger.Errorf("Remote %s not found in rclone config", r.config.Remote)
		return ErrRemoteNotFound
	}

	r.logger.Infof("Initialized rclone storage with remote: %s", r.config.Remote)
	return nil
}

// Test verifies that rclone can list the configured root with the current
// remote configuration.
func (r *Rclone) Test(ctx context.Context) error {
	if _, err := r.ListFiles(ctx, ""); err != nil {
		return fmt.Errorf("rclone test failed: %w", err)
	}
	return nil
}

func (r *Rclone) Type() storenum.StorageType {
	return storenum.Rclone
}

func (r *Rclone) Name() string {
	return r.config.Name
}

func (r *Rclone) buildBaseArgs() []string {
	var args []string
	if r.config.ConfigPath != "" {
		args = append(args, "--config", r.config.ConfigPath)
	}
	args = append(args, r.config.Flags...)
	return args
}

func (r *Rclone) getRemotePath(storagePath string) (string, error) {
	remote := r.config.Remote
	if !strings.HasSuffix(remote, ":") {
		remote += ":"
	}
	fullPath, err := storagetypes.SecureJoin(r.config.BasePath, storagePath)
	if err != nil {
		return "", err
	}
	return remote + fullPath, nil
}

func (r *Rclone) Save(ctx context.Context, reader io.Reader, storagePath string) error {
	_, err := r.SaveWithPath(ctx, reader, storagePath)
	return err
}

// SaveWithPath uploads a reader and reports the path it published. Rclone's
// rcat always replaces the destination, so without an explicit overwrite the
// stream lands on a staging name first and is moved onto the first free
// candidate under a process-wide lock. That closes the same-process race; a
// writer in another process can still take the name between the re-check and
// the move, which is the documented residual race for this backend.
func (r *Rclone) SaveWithPath(ctx context.Context, reader io.Reader, storagePath string) (string, error) {
	r.logger.Infof("Saving file to %s", storagePath)
	overwrite, _ := ctx.Value(ctxkey.OverwriteExisting).(bool)
	if overwrite {
		remotePath, err := r.getRemotePath(storagePath)
		if err != nil {
			return "", err
		}
		if err := r.rcat(ctx, reader, remotePath); err != nil {
			return "", err
		}
		return storagePath, nil
	}

	requested, err := r.getRemotePath(storagePath)
	if err != nil {
		return "", err
	}
	staging := path.Join(path.Dir(requested), "."+path.Base(requested)+".part-"+xid.New().String())
	if err := r.rcat(ctx, reader, staging); err != nil {
		return "", err
	}
	published, err := r.publishStaged(ctx, staging, requested)
	if err != nil {
		r.deleteRemote(context.WithoutCancel(ctx), staging)
		return "", err
	}
	return storagetypes.RelativeToBase(r.config.BasePath, published), nil
}

// maxCandidateAttempts bounds how many names one save probes before giving up.
const maxCandidateAttempts = 100

// publishStaged moves a staged upload onto the first free candidate name. The
// existence re-check and the move form one critical section, so two saves in
// this process can never pick the same name.
func (r *Rclone) publishStaged(ctx context.Context, staging, requested string) (string, error) {
	r.publishMu.Lock()
	defer r.publishMu.Unlock()
	return publishFirstFree(requested, func(candidate string) (bool, error) {
		return r.Exists(ctx, storagetypes.RelativeToBase(r.config.BasePath, candidate))
	}, func(candidate string) error {
		return r.moveRemote(ctx, staging, candidate)
	})
}

// publishFirstFree reports the first candidate that exists() says is free and
// publishes the staged upload there. It is split from the rclone calls so the
// candidate walk is testable without the binary.
func publishFirstFree(
	requested string,
	exists func(candidate string) (bool, error),
	publish func(candidate string) error,
) (string, error) {
	candidate := requested
	for attempt := 0; attempt <= maxCandidateAttempts; attempt++ {
		taken, err := exists(candidate)
		if err != nil {
			return "", err
		}
		if !taken {
			if err := publish(candidate); err != nil {
				return "", err
			}
			return candidate, nil
		}
		candidate = storagetypes.CandidatePath(requested, attempt+1)
	}
	return "", fmt.Errorf("%w: no free path for %s after %d attempts", ErrFailedToSaveFile, requested, maxCandidateAttempts)
}

// rcat streams a reader into a remote path.
func (r *Rclone) rcat(ctx context.Context, reader io.Reader, remotePath string) error {
	args := r.buildBaseArgs()
	args = append(args, "rcat", remotePath)
	cmd := exec.CommandContext(ctx, "rclone", args...)
	cmd.Stdin = reader
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		r.logger.Errorf("Failed to save file: %v, stderr: %s", err, stderr.String())
		return fmt.Errorf("%w: %s", ErrFailedToSaveFile, stderr.String())
	}
	return nil
}

// moveRemote renames a remote path inside the same remote.
func (r *Rclone) moveRemote(ctx context.Context, from, to string) error {
	args := r.buildBaseArgs()
	args = append(args, "moveto", from, to)
	cmd := exec.CommandContext(ctx, "rclone", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		r.logger.Errorf("Failed to publish %s: %v, stderr: %s", to, err, stderr.String())
		return fmt.Errorf("%w: %s", ErrFailedToSaveFile, stderr.String())
	}
	return nil
}

// deleteRemote drops a staged upload that was never published.
func (r *Rclone) deleteRemote(ctx context.Context, remotePath string) {
	args := r.buildBaseArgs()
	args = append(args, "deletefile", remotePath)
	cmd := exec.CommandContext(ctx, "rclone", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		r.logger.Warnf("Failed to remove staged upload %s: %v, stderr: %s", remotePath, err, stderr.String())
	}
}

func (r *Rclone) Exists(ctx context.Context, storagePath string) (bool, error) {
	remotePath, err := r.getRemotePath(storagePath)
	if err != nil {
		return false, err
	}

	args := r.buildBaseArgs()
	args = append(args, "lsf", remotePath)

	cmd := exec.CommandContext(ctx, "rclone", args...)
	err = cmd.Run()
	if err == nil {
		return true, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		// rclone uses 3/4 for missing directories/files.
		if exitErr.ExitCode() == 3 || exitErr.ExitCode() == 4 {
			return false, nil
		}
	}
	return false, fmt.Errorf("failed to check rclone path %s: %w", storagePath, err)
}

// lsjsonItem represents a single entry in the output of `rclone lsjson`
type lsjsonItem struct {
	Path     string `json:"Path"`
	Name     string `json:"Name"`
	Size     int64  `json:"Size"`
	MimeType string `json:"MimeType"`
	ModTime  string `json:"ModTime"`
	IsDir    bool   `json:"IsDir"`
}

// ListFiles implements storage.StorageListable
func (r *Rclone) ListFiles(ctx context.Context, dirPath string) ([]storagetypes.FileInfo, error) {
	r.logger.Infof("Listing files in %s", dirPath)

	remotePath, err := r.getRemotePath(dirPath)
	if err != nil {
		return nil, err
	}

	args := r.buildBaseArgs()
	args = append(args, "lsjson", remotePath)

	cmd := exec.CommandContext(ctx, "rclone", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		r.logger.Errorf("Failed to list files: %v, stderr: %s", err, stderr.String())
		return nil, fmt.Errorf("%w: %s", ErrFailedToListFiles, stderr.String())
	}

	var items []lsjsonItem
	if err := json.Unmarshal(stdout.Bytes(), &items); err != nil {
		r.logger.Errorf("Failed to parse lsjson output: %v", err)
		return nil, fmt.Errorf("failed to parse lsjson output: %w", err)
	}

	files := make([]storagetypes.FileInfo, 0, len(items))
	for _, item := range items {
		var modTime time.Time
		if item.ModTime != "" {
			parsedTime, err := time.Parse(time.RFC3339Nano, item.ModTime)
			if err != nil {
				r.logger.Warnf("Failed to parse mod time %q for %s: %v", item.ModTime, item.Name, err)
			} else {
				modTime = parsedTime
			}
		}

		files = append(files, storagetypes.FileInfo{
			Name:    item.Name,
			Path:    path.Join(dirPath, item.Name),
			Size:    item.Size,
			IsDir:   item.IsDir,
			ModTime: modTime,
		})
	}

	r.logger.Debugf("Found %d files/directories in %s", len(files), dirPath)
	return files, nil
}

// OpenFile implements storage.StorageReadable
func (r *Rclone) OpenFile(ctx context.Context, filePath string) (io.ReadCloser, int64, error) {
	r.logger.Infof("Opening file %s", filePath)

	remotePath, err := r.getRemotePath(filePath)
	if err != nil {
		return nil, 0, err
	}

	size, err := r.getFileSize(ctx, remotePath)
	if err != nil {
		r.logger.Errorf("Failed to get file size: %v", err)
		return nil, 0, fmt.Errorf("%w: %v", ErrFailedToOpenFile, err)
	}

	args := r.buildBaseArgs()
	args = append(args, "cat", remotePath)

	cmd := exec.CommandContext(ctx, "rclone", args...)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, 0, fmt.Errorf("failed to create stdout pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return nil, 0, fmt.Errorf("failed to start rclone cat: %w", err)
	}

	reader := &rcloneCatReader{
		reader: stdout,
		cmd:    cmd,
		logger: r.logger,
	}

	r.logger.Debugf("Opened file %s (size: %d bytes)", filePath, size)
	return reader, size, nil
}

// statRemote reads one path with "lsjson --stat" and returns the entry.
func (r *Rclone) statRemote(ctx context.Context, remotePath string) (lsjsonItem, error) {
	args := r.buildBaseArgs()
	args = append(args, "lsjson", "--stat", remotePath)
	cmd := exec.CommandContext(ctx, "rclone", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && (exitErr.ExitCode() == 3 || exitErr.ExitCode() == 4) {
			return lsjsonItem{}, os.ErrNotExist
		}
		return lsjsonItem{}, fmt.Errorf("rclone lsjson --stat %s: %w: %s", remotePath, err, strings.TrimSpace(stderr.String()))
	}
	var item lsjsonItem
	if err := json.Unmarshal(stdout.Bytes(), &item); err != nil {
		return lsjsonItem{}, fmt.Errorf("decode rclone lsjson --stat %s: %w", remotePath, err)
	}
	return item, nil
}

// Stat implements StorageStatter.
func (r *Rclone) Stat(ctx context.Context, storagePath string) (storagetypes.FileInfo, error) {
	relative, err := storagetypes.SecureJoin("", storagePath)
	if err != nil {
		return storagetypes.FileInfo{}, err
	}
	remotePath, err := r.getRemotePath(relative)
	if err != nil {
		return storagetypes.FileInfo{}, err
	}
	item, err := r.statRemote(ctx, remotePath)
	if err != nil {
		return storagetypes.FileInfo{}, err
	}
	var modTime time.Time
	if item.ModTime != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, item.ModTime); err == nil {
			modTime = parsed
		}
	}
	name := item.Name
	if name == "" {
		name = path.Base(relative)
	}
	return storagetypes.FileInfo{
		Name:    name,
		Path:    relative,
		Size:    item.Size,
		IsDir:   item.IsDir,
		ModTime: modTime,
	}, nil
}

// Delete implements StorageDeleter. rclone's deletefile refuses a directory, and
// the stat first turns a missing path into os.ErrNotExist.
func (r *Rclone) Delete(ctx context.Context, storagePath string) error {
	info, err := r.Stat(ctx, storagePath)
	if err != nil {
		return err
	}
	if info.IsDir {
		return fmt.Errorf("%w: %s", storagetypes.ErrDirectory, storagePath)
	}
	remotePath, err := r.getRemotePath(storagePath)
	if err != nil {
		return err
	}
	args := r.buildBaseArgs()
	args = append(args, "deletefile", remotePath)
	cmd := exec.CommandContext(ctx, "rclone", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("rclone deletefile %s: %w: %s", storagePath, err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// Copy implements StorageCopier with rclone's server-side copy.
func (r *Rclone) Copy(ctx context.Context, sourcePath, targetPath string, overwrite bool) (string, error) {
	return r.copyOrMove(ctx, "copyto", sourcePath, targetPath, overwrite)
}

// Move implements StorageMover. A cross-remote moveto streams through this
// process and is not atomic, so the intent row makes it resumable.
func (r *Rclone) Move(ctx context.Context, sourcePath, targetPath string, overwrite bool) (string, error) {
	return r.copyOrMove(ctx, "moveto", sourcePath, targetPath, overwrite)
}

func (r *Rclone) copyOrMove(ctx context.Context, command, sourcePath, targetPath string, overwrite bool) (string, error) {
	source, err := storagetypes.SecureJoin("", sourcePath)
	if err != nil {
		return "", err
	}
	target, err := storagetypes.SecureJoin("", targetPath)
	if err != nil {
		return "", err
	}
	if source == "" || target == "" {
		return "", fmt.Errorf("rclone: %s needs a source and a target path", command)
	}
	if source == target {
		return target, nil
	}
	sourceInfo, err := r.Stat(ctx, source)
	if err != nil {
		return "", err
	}
	if sourceInfo.IsDir {
		return "", fmt.Errorf("%w: %s", storagetypes.ErrDirectory, sourcePath)
	}
	targetExists, err := r.Exists(ctx, target)
	if err != nil {
		return "", err
	}
	if targetExists && !overwrite {
		return "", fmt.Errorf("%w: %s", storagetypes.ErrAlreadyExists, targetPath)
	}
	sourceRemote, err := r.getRemotePath(source)
	if err != nil {
		return "", err
	}
	targetRemote, err := r.getRemotePath(target)
	if err != nil {
		return "", err
	}
	if command == "moveto" {
		storageID := r.config.GetID()
		if storageID == 0 {
			return "", storagetypes.ErrStorageIDUnbound
		}
		// The intent covers the copy half: a failed moveto leaves both paths in
		// place, and ResumeMoves decides which side holds the data.
		if err := database.RecordFileMoveIntent(ctx, storageID, source, target, overwrite); err != nil {
			return "", err
		}
	}
	args := r.buildBaseArgs()
	args = append(args, command, sourceRemote, targetRemote)
	cmd := exec.CommandContext(ctx, "rclone", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if command == "moveto" {
			if clearErr := database.ClearFileMoveIntent(ctx, r.config.GetID(), source); clearErr != nil {
				r.logger.Warnf("Failed to clear move intent for %s: %v", source, clearErr)
			}
		}
		return "", fmt.Errorf("rclone %s %s -> %s: %w: %s", command, sourcePath, targetPath, err, strings.TrimSpace(stderr.String()))
	}
	if command == "moveto" {
		if err := database.ClearFileMoveIntent(ctx, r.config.GetID(), source); err != nil {
			r.logger.Warnf("Failed to clear move intent for %s: %v", source, err)
		}
	}
	return target, nil
}

// ResumeMoves finishes moves interrupted between their copy and delete. rclone
// reports the same source and target sizes for a completed copy, which is the
// same heuristic the S3 backend uses.
func (r *Rclone) ResumeMoves(ctx context.Context) error {
	storageID := r.config.GetID()
	if storageID == 0 {
		return nil
	}
	intents, err := database.ListFileMoveIntents(ctx, storageID)
	if err != nil {
		return err
	}
	for _, intent := range intents {
		r.resumeMove(ctx, intent)
	}
	return nil
}

func (r *Rclone) resumeMove(ctx context.Context, intent database.FileMoveIntent) {
	sourceInfo, sourceErr := r.Stat(ctx, intent.SourcePath)
	targetInfo, targetErr := r.Stat(ctx, intent.TargetPath)
	switch {
	case errors.Is(sourceErr, os.ErrNotExist) && errors.Is(targetErr, os.ErrNotExist):
	case errors.Is(sourceErr, os.ErrNotExist):
		r.logger.Infof("Move %s -> %s had already completed", intent.SourcePath, intent.TargetPath)
	case sourceErr != nil:
		r.logger.Warnf("Cannot resume move %s: %v", intent.SourcePath, sourceErr)
		return
	case errors.Is(targetErr, os.ErrNotExist):
		if _, err := r.Move(ctx, intent.SourcePath, intent.TargetPath, intent.Overwrite); err != nil {
			r.logger.Warnf("Failed to resume move %s -> %s: %v", intent.SourcePath, intent.TargetPath, err)
			return
		}
		return
	case targetErr != nil:
		r.logger.Warnf("Cannot resume move %s: %v", intent.SourcePath, targetErr)
		return
	case targetInfo.Size != sourceInfo.Size:
		r.logger.Warnf("Leaving move %s unfinished: %s holds a different object", intent.SourcePath, intent.TargetPath)
	}
	if err := database.ClearFileMoveIntent(ctx, intent.StorageID, intent.SourcePath); err != nil {
		r.logger.Warnf("Failed to clear move intent for %s: %v", intent.SourcePath, err)
	}
}

// getFileSize reads one path with "lsjson --stat". A missing file reports
// os.ErrNotExist and a directory is an error: returning a zero size with no
// error would hand the caller an empty reader for a path that does not
// exist.
func (r *Rclone) getFileSize(ctx context.Context, remotePath string) (int64, error) {
	args := r.buildBaseArgs()
	args = append(args, "lsjson", "--stat", remotePath)

	cmd := exec.CommandContext(ctx, "rclone", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 3 {
			return 0, fmt.Errorf("%s: %w", remotePath, os.ErrNotExist)
		}
		return 0, fmt.Errorf("rclone lsjson --stat %s: %w: %s", remotePath, err, strings.TrimSpace(stderr.String()))
	}

	var item lsjsonItem
	if err := json.Unmarshal(stdout.Bytes(), &item); err != nil {
		return 0, fmt.Errorf("decode rclone lsjson --stat %s: %w", remotePath, err)
	}
	if item.IsDir {
		return 0, fmt.Errorf("%s is a directory, not a file", remotePath)
	}
	return item.Size, nil
}

type rcloneCatReader struct {
	reader io.ReadCloser
	cmd    *exec.Cmd
	logger *log.Logger
}

func (r *rcloneCatReader) Read(p []byte) (n int, err error) {
	return r.reader.Read(p)
}

func (r *rcloneCatReader) Close() error {
	closeErr := r.reader.Close()
	// Kill the cat process so Wait cannot block on a hung pipe.
	if r.cmd.Process != nil {
		if err := r.cmd.Process.Kill(); err != nil {
			r.logger.Warnf("Failed to kill rclone cat process: %v", err)
		}
	}
	if err := r.cmd.Wait(); err != nil {
		r.logger.Warnf("rclone cat process exited with error: %v", err)
	}
	if closeErr != nil {
		return fmt.Errorf("close rclone cat pipe: %w", closeErr)
	}
	return nil
}

// Close releases nothing: every rclone call is a short-lived process. It
// exists so every storage satisfies StorageCloser.
func (r *Rclone) Close() {}
