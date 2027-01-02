package dirutil

import (
	"errors"
	"strings"
)

// ErrRelDirPathTraversal is returned for a path that contains a ".." segment.
// Such a path is rejected, never rewritten: SanitizeRelDirPath drops ".." and
// would silently place the file in a different directory than the one the
// user asked for.
var ErrRelDirPathTraversal = errors.New("path must not contain '..' segments")

// ContainsTraversal reports whether p contains a ".." segment. Both POSIX and
// Windows separators are treated as path separators, and a trailing segment
// counts, so "a/.." and ".." are both traversals.
func ContainsTraversal(p string) bool {
	normalized := strings.ReplaceAll(p, `\`, "/")
	for _, seg := range strings.Split(normalized, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

// ValidateUserRelPath validates a path a user asked to persist (a stored dir, a
// rule directory, a preset base path). It rejects traversal segments and the
// absolute forms SanitizeRelDirPath already refuses, and returns nil for an
// empty path, which means the storage root.
func ValidateUserRelPath(p string) error {
	if ContainsTraversal(p) {
		return ErrRelDirPathTraversal
	}
	_, err := SanitizeRelDirPath(p)
	return err
}
