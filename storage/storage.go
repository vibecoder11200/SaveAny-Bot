package storage

import (
	"bytes"
	"context"
	"fmt"
	"io"

	storcfg "github.com/krau/SaveAny-Bot/config/storage"
	"github.com/krau/SaveAny-Bot/pkg/enums/ctxkey"
	storenum "github.com/krau/SaveAny-Bot/pkg/enums/storage"
	"github.com/krau/SaveAny-Bot/pkg/metadata"
	"github.com/krau/SaveAny-Bot/pkg/storagetypes"
	"github.com/krau/SaveAny-Bot/storage/alist"
	"github.com/krau/SaveAny-Bot/storage/local"
	"github.com/krau/SaveAny-Bot/storage/rclone"
	"github.com/krau/SaveAny-Bot/storage/s3"
	"github.com/krau/SaveAny-Bot/storage/telegram"
	"github.com/krau/SaveAny-Bot/storage/webdav"
)

type Storage interface {
	// Init 只应该在创建存储时调用一次
	Init(ctx context.Context, cfg storcfg.StorageConfig) error
	Type() storenum.StorageType
	Name() string
	Save(ctx context.Context, reader io.Reader, storagePath string) error
	// Exists reports whether storagePath exists. Backend/query failures must be
	// returned as an error rather than treated as "not found".
	Exists(ctx context.Context, storagePath string) (bool, error)
}

type StorageCannotStream interface {
	Storage
	CannotStream() string
}

// StorageBatchSaver can preserve relationships between files when saving a
// logical batch, such as a Telegram media album.
type StorageBatchSaver interface {
	Storage
	SaveBatch(ctx context.Context, items []storagetypes.BatchItem) error
}

// StorageBatchProgressSaver reports confirmed upload progress for each item in
// a logical batch. The item index matches the items slice passed to
// SaveBatchWithProgress, and the result holds the actual storage path of
// every item in that same order after any backend conflict resolution.
type StorageBatchProgressSaver interface {
	StorageBatchSaver
	SaveBatchWithProgress(
		ctx context.Context,
		items []storagetypes.BatchItem,
		onProgress func(index int, uploaded, total int64),
	) ([]string, error)
}

// StorageProgressSaver reports bytes after the backend has accepted them for
// upload. Backends with native progress support should implement this instead
// of relying on progress inferred from reads of the input stream. The result
// is the actual storage path after any conflict resolution, so callers can
// record what was really written.
type StorageProgressSaver interface {
	Storage
	SaveWithProgress(
		ctx context.Context,
		reader io.Reader,
		storagePath string,
		onProgress func(uploaded, total int64),
	) (string, error)
}

type StorageListable interface {
	Storage
	ListFiles(ctx context.Context, dirPath string) ([]storagetypes.FileInfo, error)
}

// StorageTester verifies that the backend can reach its configured target.
// It is used by storage connection tests before falling back to ListFiles or
// Exists.
type StorageTester interface {
	Storage
	Test(ctx context.Context) error
}

// StorageSidecarWriter lets a backend define how metadata sidecars are stored.
// Telegram storage implements it as a no-op because metadata is consumed during
// the upload instead of being written as a separate chat message.
type StorageSidecarWriter interface {
	Storage
	WriteMetadataSidecar(ctx context.Context, actualPath string, data []byte) error
}

// WriteMetadataSidecar writes a normalized metadata sidecar using the backend
// policy, defaulting to a sidecar file next to the actual saved path.
func WriteMetadataSidecar(ctx context.Context, st Storage, actualPath string, data []byte) error {
	ctx = context.WithValue(ctx, ctxkey.ContentLength, int64(len(data)))
	if writer, ok := st.(StorageSidecarWriter); ok {
		return writer.WriteMetadataSidecar(ctx, actualPath, data)
	}
	return st.Save(WithOverwrite(ctx), bytes.NewReader(data), actualPath+metadata.MetaSuffix)
}

// StoragePathSaver returns the actual path assigned by a backend after any
// conflict resolution. Backends without this interface use the requested path.
type StoragePathSaver interface {
	Storage
	SaveWithPath(ctx context.Context, reader io.Reader, storagePath string) (string, error)
}

// SaveWithPath saves a reader and returns the actual storage path when the
// backend can report it.
func SaveWithPath(ctx context.Context, st Storage, reader io.Reader, storagePath string) (string, error) {
	if saver, ok := st.(StoragePathSaver); ok {
		return saver.SaveWithPath(ctx, reader, storagePath)
	}
	return storagePath, st.Save(ctx, reader, storagePath)
}

type StorageReadable interface {
	Storage
	OpenFile(ctx context.Context, filePath string) (io.ReadCloser, int64, error)
}

// StorageStatter reports one path without listing its parent directory. The
// result decides per-file action availability: a directory has no delete, and a
// path the backend cannot resolve has none either.
type StorageStatter interface {
	Storage
	Stat(ctx context.Context, storagePath string) (storagetypes.FileInfo, error)
}

// StorageDeleter removes exactly one file. A directory path must be rejected
// with ErrDirectory: deletion is never recursive unless the backend also
// implements StorageRecursiveDeleter, so a caller can never destroy a tree by
// naming its parent.
type StorageDeleter interface {
	Storage
	Delete(ctx context.Context, storagePath string) error
}

// StorageRecursiveDeleter opts a backend into directory deletion. No backend
// implements it in this release; the capability is reported as false so the
// console cannot offer a tree delete.
type StorageRecursiveDeleter interface {
	Storage
	DeleteDir(ctx context.Context, storagePath string) error
}

// StorageCopier copies one object and returns the path it wrote. A target that
// already exists is reported as ErrTargetExists unless overwrite is true; a
// backend never invents a new name on its own.
type StorageCopier interface {
	Storage
	Copy(ctx context.Context, sourcePath, targetPath string, overwrite bool) (string, error)
}

// StorageMover moves one object and returns the path it wrote, under the same
// conflict rule as StorageCopier. A backend whose move is not atomic records an
// intent so an interrupted move can be finished or retried.
type StorageMover interface {
	Storage
	Move(ctx context.Context, sourcePath, targetPath string, overwrite bool) (string, error)
}

// StorageMoveResumer finishes moves that were interrupted between their copy
// and their delete. Reload calls it for every storage that implements it, so a
// crash mid-move converges instead of leaving the object twice.
type StorageMoveResumer interface {
	Storage
	ResumeMoves(ctx context.Context) error
}

// Stat reports one path, or ErrNotSupported when the backend cannot.
func Stat(ctx context.Context, st Storage, storagePath string) (storagetypes.FileInfo, error) {
	statter, ok := st.(StorageStatter)
	if !ok {
		return storagetypes.FileInfo{}, fmt.Errorf("%w: stat", ErrNotSupported)
	}
	return statter.Stat(ctx, storagePath)
}

// Delete removes one file, or reports ErrNotSupported when the backend cannot.
func Delete(ctx context.Context, st Storage, storagePath string) error {
	deleter, ok := st.(StorageDeleter)
	if !ok {
		return fmt.Errorf("%w: delete", ErrNotSupported)
	}
	return deleter.Delete(ctx, storagePath)
}

// Copy copies one object, or reports ErrNotSupported when the backend cannot.
func Copy(ctx context.Context, st Storage, sourcePath, targetPath string, overwrite bool) (string, error) {
	copier, ok := st.(StorageCopier)
	if !ok {
		return "", fmt.Errorf("%w: copy", ErrNotSupported)
	}
	return copier.Copy(ctx, sourcePath, targetPath, overwrite)
}

// Move moves one object, or reports ErrNotSupported when the backend cannot.
func Move(ctx context.Context, st Storage, sourcePath, targetPath string, overwrite bool) (string, error) {
	mover, ok := st.(StorageMover)
	if !ok {
		return "", fmt.Errorf("%w: move", ErrNotSupported)
	}
	return mover.Move(ctx, sourcePath, targetPath, overwrite)
}

// CapabilitySet reports what a live storage instance can do. It is derived by
// type assertion, so a capability and its implementation cannot drift apart:
// adding an interface method makes the backend satisfy it or not, with nothing
// to keep in sync by hand.
type CapabilitySet struct {
	Stat            bool `json:"stat"`
	Delete          bool `json:"delete"`
	Copy            bool `json:"copy"`
	Move            bool `json:"move"`
	RecursiveDelete bool `json:"recursive_delete"`
	List            bool `json:"list"`
	Read            bool `json:"read"`
}

// CapabilitiesOf derives the capability set from an initialized storage.
func CapabilitiesOf(st Storage) CapabilitySet {
	if st == nil {
		return CapabilitySet{}
	}
	_, stat := st.(StorageStatter)
	_, del := st.(StorageDeleter)
	_, recursive := st.(StorageRecursiveDeleter)
	_, copyable := st.(StorageCopier)
	_, movable := st.(StorageMover)
	_, listable := st.(StorageListable)
	_, readable := st.(StorageReadable)
	return CapabilitySet{
		Stat:            stat,
		Delete:          del,
		Copy:            copyable,
		Move:            movable,
		RecursiveDelete: recursive,
		List:            listable,
		Read:            readable,
	}
}

var _ StorageProgressSaver = (*telegram.Telegram)(nil)
var _ StorageBatchProgressSaver = (*telegram.Telegram)(nil)
var _ StorageTester = (*telegram.Telegram)(nil)
var _ StorageTester = (*local.Local)(nil)
var _ StorageTester = (*alist.Alist)(nil)
var _ StorageTester = (*webdav.Webdav)(nil)
var _ StorageTester = (*s3.S3)(nil)
var _ StorageTester = (*rclone.Rclone)(nil)
var _ StoragePathSaver = (*local.Local)(nil)
var _ StoragePathSaver = (*alist.Alist)(nil)
var _ StoragePathSaver = (*webdav.Webdav)(nil)
var _ StoragePathSaver = (*s3.S3)(nil)
var _ StoragePathSaver = (*rclone.Rclone)(nil)
var _ StoragePathSaver = (*telegram.Telegram)(nil)
var _ StorageSidecarWriter = (*telegram.Telegram)(nil)

// Every backend can be closed: Reload retires a generation and closes it once
// in-flight tasks had time to drain, and registration must not depend on which
// backends happen to own resources.
var _ StorageCloser = (*alist.Alist)(nil)
var _ StorageCloser = (*local.Local)(nil)
var _ StorageCloser = (*webdav.Webdav)(nil)
var _ StorageCloser = (*s3.S3)(nil)
var _ StorageCloser = (*telegram.Telegram)(nil)
var _ StorageCloser = (*rclone.Rclone)(nil)

var _ StorageListable = (*alist.Alist)(nil)
var _ StorageReadable = (*alist.Alist)(nil)
var _ StorageListable = (*local.Local)(nil)
var _ StorageReadable = (*local.Local)(nil)
var _ StorageListable = (*rclone.Rclone)(nil)
var _ StorageReadable = (*rclone.Rclone)(nil)
var _ StorageListable = (*webdav.Webdav)(nil)
var _ StorageReadable = (*webdav.Webdav)(nil)
var _ StorageListable = (*telegram.Telegram)(nil)

// Every file-capable backend implements the whole operation set; Telegram
// answers from its ledger and reports not_supported for rows without a message
// mapping.
var _ StorageStatter = (*local.Local)(nil)
var _ StorageDeleter = (*local.Local)(nil)
var _ StorageCopier = (*local.Local)(nil)
var _ StorageMover = (*local.Local)(nil)
var _ StorageStatter = (*alist.Alist)(nil)
var _ StorageDeleter = (*alist.Alist)(nil)
var _ StorageCopier = (*alist.Alist)(nil)
var _ StorageMover = (*alist.Alist)(nil)
var _ StorageStatter = (*webdav.Webdav)(nil)
var _ StorageDeleter = (*webdav.Webdav)(nil)
var _ StorageCopier = (*webdav.Webdav)(nil)
var _ StorageMover = (*webdav.Webdav)(nil)
var _ StorageStatter = (*s3.S3)(nil)
var _ StorageDeleter = (*s3.S3)(nil)
var _ StorageCopier = (*s3.S3)(nil)
var _ StorageMover = (*s3.S3)(nil)
var _ StorageMoveResumer = (*s3.S3)(nil)
var _ StorageStatter = (*rclone.Rclone)(nil)
var _ StorageDeleter = (*rclone.Rclone)(nil)
var _ StorageCopier = (*rclone.Rclone)(nil)
var _ StorageMover = (*rclone.Rclone)(nil)
var _ StorageMoveResumer = (*rclone.Rclone)(nil)
var _ StorageStatter = (*telegram.Telegram)(nil)
var _ StorageDeleter = (*telegram.Telegram)(nil)
var _ StorageCopier = (*telegram.Telegram)(nil)
var _ StorageMover = (*telegram.Telegram)(nil)
var _ StorageMoveResumer = (*telegram.Telegram)(nil)

type StorageCloser interface {
	Storage
	Close()
}

type StorageConstructor func() Storage

var storageConstructors = map[storenum.StorageType]StorageConstructor{
	storenum.Alist:    func() Storage { return new(alist.Alist) },
	storenum.Local:    func() Storage { return new(local.Local) },
	storenum.Webdav:   func() Storage { return new(webdav.Webdav) },
	storenum.S3:       func() Storage { return new(s3.S3) },
	storenum.Telegram: func() Storage { return new(telegram.Telegram) },
	storenum.Rclone:   func() Storage { return new(rclone.Rclone) },
}

func NewStorage(ctx context.Context, cfg storcfg.StorageConfig) (Storage, error) {
	constructor, ok := storageConstructors[cfg.GetType()]
	if !ok {
		return nil, fmt.Errorf("unsupported storage type: %s", cfg.GetType())
	}

	storage := constructor()
	if err := storage.Init(ctx, cfg); err != nil {
		return nil, fmt.Errorf("failed to initialize storage %s: %w", cfg.GetName(), err)
	}

	return storage, nil
}
