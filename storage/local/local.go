package local

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/charmbracelet/log"
	"github.com/krau/SaveAny-Bot/common/utils/fsutil"
	config "github.com/krau/SaveAny-Bot/config/storage"
	"github.com/krau/SaveAny-Bot/pkg/enums/ctxkey"
	storenum "github.com/krau/SaveAny-Bot/pkg/enums/storage"
	"github.com/krau/SaveAny-Bot/pkg/storagetypes"
	"github.com/rs/xid"
)

type Local struct {
	config config.LocalStorageConfig
	logger *log.Logger
}

func (l *Local) Init(ctx context.Context, cfg config.StorageConfig) error {
	localConfig, ok := cfg.(*config.LocalStorageConfig)
	if !ok {
		return fmt.Errorf("failed to cast local config")
	}
	if err := localConfig.Validate(); err != nil {
		return err
	}
	l.config = *localConfig
	err := os.MkdirAll(localConfig.BasePath, os.ModePerm)
	if err != nil {
		return fmt.Errorf("failed to create local storage directory: %w", err)
	}
	l.logger = log.FromContext(ctx).WithPrefix(fmt.Sprintf("local[%s]", l.config.Name))
	return nil
}

// Test verifies that the configured base directory exists and is a directory.
func (l *Local) Test(ctx context.Context) error {
	info, err := os.Stat(l.config.BasePath)
	if err != nil {
		return fmt.Errorf("local base path %s is not accessible: %w", l.config.BasePath, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("local base path %s is not a directory", l.config.BasePath)
	}
	return nil
}

func (l *Local) Type() storenum.StorageType {
	return storenum.Local
}

func (l *Local) Name() string {
	return l.config.Name
}

func (l *Local) JoinStoragePath(path string) string {
	return filepath.Join(l.config.BasePath, path)
}

func (l *Local) cleanStoragePath(storagePath string) (string, error) {
	clean := filepath.Clean(storagePath)
	if clean == "." {
		clean = ""
	}
	if clean != "" && !filepath.IsLocal(clean) {
		return "", fmt.Errorf("%w: local: %s", storagetypes.ErrPathEscape, storagePath)
	}
	return clean, nil
}

func (l *Local) openRoot(create bool) (*os.Root, error) {
	if create {
		if err := os.MkdirAll(l.config.BasePath, os.ModePerm); err != nil {
			return nil, fmt.Errorf("failed to create local storage directory: %w", err)
		}
	}
	root, err := os.OpenRoot(l.config.BasePath)
	if err != nil {
		return nil, fmt.Errorf("failed to open local storage root: %w", err)
	}
	return root, nil
}

func (l *Local) Save(ctx context.Context, r io.Reader, storagePath string) error {
	_, err := l.SaveWithPath(ctx, r, storagePath)
	return err
}

// SaveWithPath saves a file and returns its actual storage-relative path after
// conflict resolution.
func (l *Local) SaveWithPath(ctx context.Context, r io.Reader, storagePath string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	l.logger.Infof("Saving file to %s", storagePath)
	clean, err := l.cleanStoragePath(storagePath)
	if err != nil {
		return "", err
	}
	if clean == "" {
		return "", fmt.Errorf("local: storage path is empty")
	}
	root, err := l.openRoot(true)
	if err != nil {
		return "", err
	}
	defer root.Close()
	overwrite, _ := ctx.Value(ctxkey.OverwriteExisting).(bool)
	if !overwrite {
		clean, err = fsutil.UniquePath("", clean, func(candidate string) (bool, error) {
			return l.existsPathE(root, candidate)
		}, 1000)
		if err != nil {
			return "", err
		}
	}
	if err := root.MkdirAll(filepath.Dir(clean), os.ModePerm); err != nil {
		return "", fmt.Errorf("failed to create directory: %w", err)
	}
	// Write beside the target and rename, so a failed copy never leaves a
	// truncated file under the final name.
	tempFile, tempPath, err := l.createTempFile(root, filepath.Dir(clean), filepath.Base(clean))
	if err != nil {
		return "", fmt.Errorf("failed to create file: %w", err)
	}
	removeTemp := true
	defer func() {
		if removeTemp {
			if err := root.Remove(tempPath); err != nil && !errors.Is(err, os.ErrNotExist) {
				l.logger.Warnf("Failed to remove temporary file %s: %v", tempPath, err)
			}
		}
	}()
	if _, err := io.Copy(tempFile, contextReader{ctx, r}); err != nil {
		return "", errors.Join(err, tempFile.Close())
	}
	if err := tempFile.Chmod(0o644); err != nil {
		return "", errors.Join(err, tempFile.Close())
	}
	if err := tempFile.Close(); err != nil {
		return "", err
	}
	if !overwrite {
		if err := storagetypes.Publish(ctx, func() error {
			return l.publishNoReplace(root, tempPath, clean, root.Link)
		}); err != nil {
			return "", err
		}
		if err := root.Remove(tempPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		removeTemp = false
		// Persisted/API-visible paths use the repository's slash convention;
		// the OS-native form stays internal to the os.Root calls above.
		return filepath.ToSlash(clean), nil
	}
	if err := storagetypes.Publish(ctx, func() error { return root.Rename(tempPath, clean) }); err != nil {
		return "", err
	}
	removeTemp = false
	return filepath.ToSlash(clean), nil
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

// publishStripes serialise the no-replace fallback per destination inside this
// process: Lstat followed by Rename is not atomic, and os.Root.Rename replaces
// an existing target on Windows. Cross-process races remain, but all task
// workers share this process, which is the run that could clobber.
var publishStripes [64]sync.Mutex

func publishStripe(root *os.Root, storagePath string) *sync.Mutex {
	h := fnv.New32a()
	if root != nil {
		_, _ = h.Write([]byte(root.Name()))
	}
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(storagePath))
	return &publishStripes[h.Sum32()%uint32(len(publishStripes))]
}

func (l *Local) publishNoReplace(root *os.Root, tempPath, storagePath string, link func(string, string) error) error {
	err := link(tempPath, storagePath)
	if err == nil {
		return nil
	}
	if errors.Is(err, os.ErrExist) {
		return storagetypes.ErrAlreadyExists
	}

	// Hard links are unavailable on some FUSE filesystems, including rclone
	// mounts. Same-directory rename remains supported there, so use it after
	// confirming the target did not appear after UniquePath ran. The stripe
	// lock makes the check+rename atomic for this process.
	stripe := publishStripe(root, storagePath)
	stripe.Lock()
	defer stripe.Unlock()
	if _, statErr := root.Lstat(storagePath); statErr == nil {
		return storagetypes.ErrAlreadyExists
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return errors.Join(err, statErr)
	}
	l.logger.Debugf("Hard link publish failed for %s, falling back to rename: %v", storagePath, err)
	if renameErr := root.Rename(tempPath, storagePath); renameErr != nil {
		if errors.Is(renameErr, os.ErrExist) {
			return storagetypes.ErrAlreadyExists
		}
		return errors.Join(err, renameErr)
	}
	return nil
}

func (l *Local) createTempFile(root *os.Root, dir, name string) (*os.File, string, error) {
	for range 3 {
		tempPath := filepath.Join(dir, "."+name+".part-"+xid.New().String())
		file, err := root.OpenFile(tempPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			return file, tempPath, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, "", err
		}
	}
	return nil, "", fmt.Errorf("failed to allocate a unique temporary file")
}

func (l *Local) Exists(ctx context.Context, storagePath string) (bool, error) {
	clean, err := l.cleanStoragePath(storagePath)
	if err != nil {
		return false, err
	}
	root, err := l.openRoot(false)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	defer root.Close()
	return l.existsPathE(root, clean)
}

func (l *Local) existsPathE(root *os.Root, storagePath string) (bool, error) {
	clean, err := l.cleanStoragePath(storagePath)
	if err != nil {
		return false, err
	}
	if clean == "" {
		clean = "."
	}
	_, err = root.Stat(clean)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

// ListFiles implements StorageListable interface
func (l *Local) ListFiles(ctx context.Context, dirPath string) ([]storagetypes.FileInfo, error) {
	clean, err := l.cleanStoragePath(dirPath)
	if err != nil {
		return nil, err
	}
	if clean == "" {
		clean = "."
	}
	root, err := l.openRoot(false)
	if err != nil {
		return nil, fmt.Errorf("failed to open local storage root: %w", err)
	}
	defer root.Close()
	dir, err := root.Open(clean)
	if err != nil {
		return nil, fmt.Errorf("failed to read directory %s: %w", dirPath, err)
	}
	entries, readErr := dir.ReadDir(-1)
	if closeErr := dir.Close(); readErr == nil {
		readErr = closeErr
	}
	if readErr != nil {
		return nil, fmt.Errorf("failed to read directory %s: %w", dirPath, readErr)
	}

	files := make([]storagetypes.FileInfo, 0, len(entries))
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			l.logger.Warnf("Failed to get file info for %s: %v", entry.Name(), err)
			continue
		}

		filePath := filepath.Join(clean, entry.Name())
		if clean == "." {
			filePath = entry.Name()
		}
		files = append(files, storagetypes.FileInfo{
			Name:    entry.Name(),
			Path:    filePath,
			Size:    info.Size(),
			IsDir:   entry.IsDir(),
			ModTime: info.ModTime(),
		})
	}

	return files, nil
}

// OpenFile implements StorageReadable interface
func (l *Local) OpenFile(ctx context.Context, filePath string) (io.ReadCloser, int64, error) {
	clean, err := l.cleanStoragePath(filePath)
	if err != nil {
		return nil, 0, err
	}

	root, err := l.openRoot(false)
	if err != nil {
		return nil, 0, err
	}
	defer root.Close()
	file, err := root.Open(clean)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to open file %s: %w", filePath, err)
	}

	stat, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, 0, fmt.Errorf("failed to stat file %s: %w", filePath, err)
	}

	return file, stat.Size(), nil
}

// Stat implements StorageStatter.
func (l *Local) Stat(ctx context.Context, storagePath string) (storagetypes.FileInfo, error) {
	clean, err := l.cleanStoragePath(storagePath)
	if err != nil {
		return storagetypes.FileInfo{}, err
	}
	lookup := clean
	if lookup == "" {
		lookup = "."
	}
	root, err := l.openRoot(false)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return storagetypes.FileInfo{}, os.ErrNotExist
		}
		return storagetypes.FileInfo{}, err
	}
	defer root.Close()
	info, err := root.Stat(lookup)
	if err != nil {
		return storagetypes.FileInfo{}, err
	}
	name := info.Name()
	if clean != "" {
		name = filepath.Base(clean)
	}
	return storagetypes.FileInfo{
		Name:    name,
		Path:    filepath.ToSlash(clean),
		Size:    info.Size(),
		IsDir:   info.IsDir(),
		ModTime: info.ModTime(),
	}, nil
}

// Delete implements StorageDeleter. Directories are refused rather than
// removed: an empty directory delete would still let a caller walk a tree one
// level at a time, and the console offers no such action.
func (l *Local) Delete(ctx context.Context, storagePath string) error {
	clean, err := l.cleanStoragePath(storagePath)
	if err != nil {
		return err
	}
	if clean == "" {
		return fmt.Errorf("local: refusing to delete the storage root")
	}
	root, err := l.openRoot(false)
	if err != nil {
		return err
	}
	defer root.Close()
	info, err := root.Stat(clean)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("%w: %s", storagetypes.ErrDirectory, storagePath)
	}
	l.logger.Infof("Deleting %s", clean)
	return root.Remove(clean)
}

// Copy implements StorageCopier. The copy lands on a temporary name and is
// published without replacing an existing target, so a concurrent writer wins
// instead of losing its file. overwrite replaces the target atomically.
func (l *Local) Copy(ctx context.Context, sourcePath, targetPath string, overwrite bool) (string, error) {
	source, err := l.cleanStoragePath(sourcePath)
	if err != nil {
		return "", err
	}
	target, err := l.cleanStoragePath(targetPath)
	if err != nil {
		return "", err
	}
	if source == "" || target == "" {
		return "", fmt.Errorf("local: copy needs a source and a target path")
	}
	root, err := l.openRoot(false)
	if err != nil {
		return "", err
	}
	defer root.Close()
	info, err := root.Stat(source)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", fmt.Errorf("%w: %s", storagetypes.ErrDirectory, sourcePath)
	}
	if err := l.ensureFreeTarget(root, target, overwrite); err != nil {
		return "", err
	}
	sourceFile, err := root.Open(source)
	if err != nil {
		return "", err
	}
	defer sourceFile.Close()
	if err := root.MkdirAll(filepath.Dir(target), os.ModePerm); err != nil {
		return "", fmt.Errorf("failed to create directory: %w", err)
	}
	tempFile, tempPath, err := l.createTempFile(root, filepath.Dir(target), filepath.Base(target))
	if err != nil {
		return "", fmt.Errorf("failed to create file: %w", err)
	}
	removeTemp := true
	defer func() {
		if removeTemp {
			if err := root.Remove(tempPath); err != nil && !errors.Is(err, os.ErrNotExist) {
				l.logger.Warnf("Failed to remove temporary file %s: %v", tempPath, err)
			}
		}
	}()
	if _, err := io.Copy(tempFile, contextReader{ctx, sourceFile}); err != nil {
		return "", errors.Join(err, tempFile.Close())
	}
	if err := tempFile.Chmod(0o644); err != nil {
		return "", errors.Join(err, tempFile.Close())
	}
	if err := tempFile.Close(); err != nil {
		return "", err
	}
	if overwrite {
		if err := storagetypes.Publish(ctx, func() error { return root.Rename(tempPath, target) }); err != nil {
			return "", err
		}
		removeTemp = false
		return filepath.ToSlash(target), nil
	}
	if err := storagetypes.Publish(ctx, func() error {
		return l.publishNoReplace(root, tempPath, target, root.Link)
	}); err != nil {
		return "", err
	}
	if err := root.Remove(tempPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	removeTemp = false
	return filepath.ToSlash(target), nil
}

// Move implements StorageMover with a rename, so the bytes never leave the
// filesystem.
func (l *Local) Move(ctx context.Context, sourcePath, targetPath string, overwrite bool) (string, error) {
	source, err := l.cleanStoragePath(sourcePath)
	if err != nil {
		return "", err
	}
	target, err := l.cleanStoragePath(targetPath)
	if err != nil {
		return "", err
	}
	if source == "" || target == "" {
		return "", fmt.Errorf("local: move needs a source and a target path")
	}
	if source == target {
		return filepath.ToSlash(target), nil
	}
	root, err := l.openRoot(false)
	if err != nil {
		return "", err
	}
	defer root.Close()
	info, err := root.Stat(source)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", fmt.Errorf("%w: %s", storagetypes.ErrDirectory, sourcePath)
	}
	if err := root.MkdirAll(filepath.Dir(target), os.ModePerm); err != nil {
		return "", fmt.Errorf("failed to create directory: %w", err)
	}
	if overwrite {
		if err := storagetypes.Publish(ctx, func() error { return root.Rename(source, target) }); err != nil {
			return "", err
		}
		return filepath.ToSlash(target), nil
	}
	// os.Root.Rename replaces an existing target on Windows, so the check and
	// the rename share the same stripe lock inside publishNoReplace.
	stripe := publishStripe(root, target)
	stripe.Lock()
	defer stripe.Unlock()
	if _, statErr := root.Lstat(target); statErr == nil {
		return "", fmt.Errorf("%w: %s", storagetypes.ErrAlreadyExists, targetPath)
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return "", statErr
	}
	if err := storagetypes.Publish(ctx, func() error { return root.Rename(source, target) }); err != nil {
		return "", err
	}
	return filepath.ToSlash(target), nil
}

// ensureFreeTarget rejects an occupied target unless overwrite was requested.
func (l *Local) ensureFreeTarget(root *os.Root, target string, overwrite bool) error {
	if overwrite {
		return nil
	}
	if _, err := root.Lstat(target); err == nil {
		return fmt.Errorf("%w: %s", storagetypes.ErrAlreadyExists, target)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Close releases nothing: local saves open and close their files per call.
// It exists so every storage satisfies StorageCloser.
func (l *Local) Close() {}
