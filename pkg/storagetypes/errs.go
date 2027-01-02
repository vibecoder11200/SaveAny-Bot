package storagetypes

import "errors"

// ErrNotSupported reports that a backend cannot perform the requested
// operation, or that the operation is unsafe for the given path. Callers map it
// to 501 and hide the action instead of retrying.
var ErrNotSupported = errors.New("storage operation not supported")

// ErrDirectory reports that a file operation was asked to act on a directory.
// Deletion is never recursive: a backend refuses rather than guessing whether
// the caller meant the whole tree.
var ErrDirectory = errors.New("storage path is a directory")

// ErrAmbiguousPath reports that a ledger-backed backend cannot resolve a path
// to exactly one remote object, so a mutating operation would be a guess.
var ErrAmbiguousPath = errors.New("storage path maps to more than one object")
