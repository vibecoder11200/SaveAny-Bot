package fsutil

import (
	"io/fs"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// DirSizeSummary is what one directory walk reports: the size of every regular
// file under the path, and the subset that is a resume sidecar. /status shows
// both, so it needs them from a single walk.
type DirSizeSummary struct {
	Total  int64
	Resume int64
}

// dirSizeCache memoizes the walk per path: a /status burst or a few users
// must not stack concurrent full-tree walks on a 100k-file cache dir.
// WalkDir is uncancellable — a naive timeout would leak the goroutine, so
// instead of timing out, in-flight paths share one walk (single flight) and
// finished results live for dirSizeTTL.
var (
	dirSizeMu    sync.Mutex
	dirSizeInFlt = make(map[string]*dirSizeCall)
	dirSizeRes   = make(map[string]dirSizeSummaryResult)
)

const dirSizeTTL = 60 * time.Second

type dirSizeCall struct {
	wg      sync.WaitGroup
	summary DirSizeSummary
	err     error
}

type dirSizeSummaryResult struct {
	summary DirSizeSummary
	err     error
	at      time.Time
}

// DirSize sums the file sizes under path.
func DirSize(path string) (int64, error) {
	summary, err := DirSizeByKind(path)
	return summary.Total, err
}

// DirSizeByKind sums the file sizes under path and separates the resume
// sidecars (.part/.bitmap). Unreadable entries are skipped — an ops readout
// must never fail hard on one locked file, but a root that cannot be read is
// an error. Concurrent calls for the same path share one walk; results are
// cached for one minute.
func DirSizeByKind(path string) (DirSizeSummary, error) {
	dirSizeMu.Lock()
	if res, ok := dirSizeRes[path]; ok && time.Since(res.at) < dirSizeTTL {
		dirSizeMu.Unlock()
		return res.summary, res.err
	}
	if call, ok := dirSizeInFlt[path]; ok {
		dirSizeMu.Unlock()
		call.wg.Wait()
		return call.summary, call.err
	}
	call := &dirSizeCall{}
	call.wg.Add(1)
	dirSizeInFlt[path] = call
	dirSizeMu.Unlock()

	var summary DirSizeSummary
	err := filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == path {
				// The root itself failed: there is no readout at all.
				return err
			}
			// Skip unreadable entries: a size readout is best-effort.
			return nil
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		summary.Total += info.Size()
		if isResumeSidecar(d.Name()) {
			summary.Resume += info.Size()
		}
		return nil
	})

	call.summary, call.err = summary, err
	call.wg.Done()

	dirSizeMu.Lock()
	delete(dirSizeInFlt, path)
	if err == nil {
		dirSizeRes[path] = dirSizeSummaryResult{summary: summary, at: time.Now()}
	}
	dirSizeMu.Unlock()
	return summary, err
}

// isResumeSidecar reports whether name is a v1 resume artifact: the download
// .part payload and its .bitmap progress file.
func isResumeSidecar(name string) bool {
	return strings.HasSuffix(name, ".part") || strings.HasSuffix(name, ".bitmap")
}
