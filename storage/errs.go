package storage

import (
	"errors"

	"github.com/krau/SaveAny-Bot/pkg/storagetypes"
)

var (
	ErrStorageNameEmpty = errors.New("storage name is empty")
)

// The sentinels below are defined in storagetypes because backends are imported
// by this package and cannot import it back. These names are the storage-level
// contract the API maps to status codes.
var (
	// ErrNotSupported reports that a backend cannot perform an operation, or
	// that the operation is unsafe for the path (a directory delete, an
	// unmapped Telegram ledger row).
	ErrNotSupported = storagetypes.ErrNotSupported
	// ErrDirectory reports that a file operation addressed a directory.
	ErrDirectory = storagetypes.ErrDirectory
	// ErrAmbiguousPath reports that a path resolves to more than one object.
	ErrAmbiguousPath = storagetypes.ErrAmbiguousPath
	// ErrTargetExists reports that a copy or move target is occupied and the
	// caller did not ask to overwrite it.
	ErrTargetExists = storagetypes.ErrAlreadyExists
)
