package storagetypes

import (
	"errors"
	"fmt"
	"path"
	"strings"
)

var ErrPathEscape = errors.New("storage path escapes the configured base path")

// SecureJoin joins a user-provided storage path to a backend base path.
//
// Storage paths are always relative to the configured base. The helper rejects
// NUL bytes and paths that would climb above the base, and normalizes both
// slash styles so a value that is safe on Windows is also safe on remote
// backends.
func SecureJoin(base, storagePath string) (string, error) {
	if strings.ContainsRune(storagePath, 0) {
		return "", errors.New("storage path contains a NUL byte")
	}

	normalized := strings.ReplaceAll(storagePath, "\\", "/")
	normalized = strings.TrimPrefix(normalized, "/")
	cleaned := path.Clean(normalized)
	if cleaned == "." {
		cleaned = ""
	}
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", ErrPathEscape
	}

	base = strings.ReplaceAll(base, "\\", "/")
	base = strings.Trim(base, "/")
	base = path.Clean(base)
	if base == "." {
		base = ""
	}
	if base == ".." || strings.HasPrefix(base, "../") {
		return "", ErrPathEscape
	}
	if base == "" {
		return cleaned, nil
	}
	if cleaned == "" {
		return base, nil
	}
	return path.Join(base, cleaned), nil
}

// ErrAlreadyExists is returned by backends that can atomically create a file
// without replacing an existing object.
var ErrAlreadyExists = errors.New("storage path already exists")

// ErrStorageIDUnbound reports that an initialized storage cannot be mapped to
// its database record. Ledger-backed backends depend on that id, so they
// refuse to guess rather than bookkeeping against storage 0.
var ErrStorageIDUnbound = errors.New("storage database id is not bound")

// RelativeToBase reverses SecureJoin: it returns fullPath relative to base,
// which is the form callers record for a saved file. A path outside base is
// returned unchanged apart from a leading slash.
func RelativeToBase(base, fullPath string) string {
	base = strings.Trim(path.Clean(strings.ReplaceAll(base, "\\", "/")), "/")
	clean := strings.Trim(path.Clean(strings.ReplaceAll(fullPath, "\\", "/")), "/")
	if base == "" || base == "." {
		return clean
	}
	if clean == base {
		return ""
	}
	if rel, ok := strings.CutPrefix(clean, base+"/"); ok {
		return rel
	}
	return clean
}

// CandidatePath appends a numeric suffix before the extension, the naming
// scheme every backend uses when a path is already taken.
func CandidatePath(fullPath string, attempt int) string {
	ext := path.Ext(fullPath)
	return fmt.Sprintf("%s_%d%s", strings.TrimSuffix(fullPath, ext), attempt, ext)
}
