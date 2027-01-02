package webdav

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/charmbracelet/log"
	"github.com/krau/SaveAny-Bot/common/utils/fsutil"
	config "github.com/krau/SaveAny-Bot/config/storage"
	"github.com/krau/SaveAny-Bot/pkg/enums/ctxkey"
	storenum "github.com/krau/SaveAny-Bot/pkg/enums/storage"
	"github.com/krau/SaveAny-Bot/pkg/storagetypes"
)

type Webdav struct {
	config config.WebdavStorageConfig
	client *Client
	logger *log.Logger
}

const metadataResponseHeaderTimeout = 30 * time.Second

func newHTTPClient(responseHeaderTimeout time.Duration) *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: responseHeaderTimeout,
			IdleConnTimeout:       90 * time.Second,
			MaxIdleConns:          100,
		},
	}
}

func (w *Webdav) Init(ctx context.Context, cfg config.StorageConfig) error {
	webdavConfig, ok := cfg.(*config.WebdavStorageConfig)
	if !ok {
		return fmt.Errorf("failed to cast webdav config")
	}
	if err := webdavConfig.Validate(); err != nil {
		return err
	}
	w.config = *webdavConfig
	w.logger = log.FromContext(ctx).WithPrefix(fmt.Sprintf("webdav[%s]", w.config.Name))
	uploadResponseHeaderTimeout := time.Duration(w.config.UploadResponseHeaderTimeout) * time.Second
	w.client = NewClientWithUploadHTTPClient(
		w.config.URL,
		w.config.Username,
		w.config.Password,
		newHTTPClient(metadataResponseHeaderTimeout),
		newHTTPClient(uploadResponseHeaderTimeout),
	)
	return nil
}

// Test verifies that the server answers a PROPFIND on the base path. A 404
// still proves reachability and credentials — the collection is created on
// demand by the first save — while a transport or auth failure is an error.
func (w *Webdav) Test(ctx context.Context) error {
	fullPath, err := w.JoinStoragePath("")
	if err != nil {
		return err
	}
	if _, err := w.client.Exists(ctx, fullPath); err != nil {
		return fmt.Errorf("webdav test failed: %w", err)
	}
	return nil
}

func (w *Webdav) Type() storenum.StorageType {
	return storenum.Webdav
}

func (w *Webdav) Name() string {
	return w.config.Name
}

func (w *Webdav) JoinStoragePath(p string) (string, error) {
	return storagetypes.SecureJoin(w.config.BasePath, p)
}

func (w *Webdav) Save(ctx context.Context, r io.Reader, storagePath string) error {
	_, err := w.SaveWithPath(ctx, r, storagePath)
	return err
}

// SaveWithPath writes a reader and reports the path it actually created. A
// conditional PUT that loses the race to another writer retries the next
// candidate, so two saves of one name never replace each other.
func (w *Webdav) SaveWithPath(ctx context.Context, r io.Reader, storagePath string) (string, error) {
	w.logger.Infof("Saving file to %s", storagePath)
	candidate, err := w.JoinStoragePath(storagePath)
	if err != nil {
		return "", err
	}
	overwrite, _ := ctx.Value(ctxkey.OverwriteExisting).(bool)
	if !overwrite {
		candidate, err = w.uniquePath(ctx, storagePath)
		if err != nil {
			return "", err
		}
	}

	if err := w.client.MkDir(ctx, path.Dir(candidate)); err != nil {
		return "", fmt.Errorf("failed to create directory: %w", err)
	}
	for attempt := 0; ; attempt++ {
		if overwrite {
			err = w.client.WriteFile(ctx, candidate, r)
		} else {
			err = w.client.WriteFileIfAbsent(ctx, candidate, r)
		}
		if err == nil {
			return storagetypes.RelativeToBase(w.config.BasePath, candidate), nil
		}
		if overwrite || !errors.Is(err, storagetypes.ErrAlreadyExists) {
			return "", fmt.Errorf("failed to write file: %w", err)
		}
		// The path is taken. Only a rewindable reader can be written again.
		seeker, seekable := r.(io.Seeker)
		if !seekable || attempt >= maxCandidateAttempts {
			return "", fmt.Errorf("failed to write file: %w", err)
		}
		if _, serr := seeker.Seek(0, io.SeekStart); serr != nil {
			return "", fmt.Errorf("failed to rewind reader for the next WebDAV candidate: %w", serr)
		}
		candidate, err = w.uniquePath(ctx, storagePath)
		if err != nil {
			return "", err
		}
	}
}

// maxCandidateAttempts bounds how many paths one save probes after losing
// conditional writes to concurrent writers.
const maxCandidateAttempts = 10

// uniquePath resolves the next free path for a storage path.
func (w *Webdav) uniquePath(ctx context.Context, storagePath string) (string, error) {
	return fsutil.UniquePath(w.config.BasePath, storagePath, func(c string) (bool, error) {
		return w.existsPath(ctx, c)
	}, maxCandidateAttempts)
}

// CannotStream reports that a streamed save cannot be replayed for a retry,
// so callers that need retries stage the source on disk first.
func (w *Webdav) CannotStream() string {
	return "WebDAV uploads cannot be replayed from a streaming reader"
}

func (w *Webdav) Exists(ctx context.Context, storagePath string) (bool, error) {
	w.logger.Debugf("Checking if file exists at %s", storagePath)
	fullPath, err := w.JoinStoragePath(storagePath)
	if err != nil {
		return false, err
	}
	return w.existsPath(ctx, fullPath)
}

func (w *Webdav) existsPath(ctx context.Context, storagePath string) (bool, error) {
	return w.client.Exists(ctx, storagePath)
}

// ListFiles implements storage.StorageListable
func (w *Webdav) ListFiles(ctx context.Context, dirPath string) ([]storagetypes.FileInfo, error) {
	w.logger.Infof("Listing files in %s", dirPath)

	fullPath, err := w.JoinStoragePath(dirPath)
	if err != nil {
		return nil, err
	}

	responses, err := w.client.ListDir(ctx, fullPath)
	if err != nil {
		w.logger.Errorf("Failed to list directory %s: %v", fullPath, err)
		return nil, fmt.Errorf("failed to list directory: %w", err)
	}

	files := make([]storagetypes.FileInfo, 0, len(responses))
	for _, resp := range responses {
		decodedHref, err := url.PathUnescape(resp.Href)
		if err != nil {
			w.logger.Warnf("Failed to unescape href %q: %v; using original value", resp.Href, err)
			decodedHref = resp.Href
		}

		name := path.Base(strings.TrimSuffix(decodedHref, "/"))
		if name == "" || name == "." {
			continue
		}

		var modTime time.Time
		if resp.Propstat.Prop.GetLastModified != "" {
			// Try RFC1123 format (standard for WebDAV)
			parsedTime, err := time.Parse(time.RFC1123, resp.Propstat.Prop.GetLastModified)
			if err != nil {
				w.logger.Warnf("Failed to parse last modified time %q for %s: %v", resp.Propstat.Prop.GetLastModified, decodedHref, err)
			} else {
				modTime = parsedTime
			}
		}

		isDir := resp.Propstat.Prop.ResourceType.IsCollection()

		fileInfo := storagetypes.FileInfo{
			Name:    name,
			Path:    path.Join(dirPath, name),
			Size:    resp.Propstat.Prop.GetContentLength,
			IsDir:   isDir,
			ModTime: modTime,
		}

		files = append(files, fileInfo)
	}

	w.logger.Debugf("Found %d files/directories in %s", len(files), dirPath)
	return files, nil
}

// OpenFile implements storage.StorageReadable
func (w *Webdav) OpenFile(ctx context.Context, filePath string) (io.ReadCloser, int64, error) {
	w.logger.Infof("Opening file %s", filePath)

	fullPath, err := w.JoinStoragePath(filePath)
	if err != nil {
		return nil, 0, err
	}

	reader, size, err := w.client.ReadFile(ctx, fullPath)
	if err != nil {
		w.logger.Errorf("Failed to open file %s: %v", fullPath, err)
		return nil, 0, fmt.Errorf("failed to open file: %w", err)
	}

	w.logger.Debugf("Opened file %s (size: %d bytes)", filePath, size)
	return reader, size, nil
}

// Stat implements StorageStatter. The reported path is storage-relative, which
// is the form the console and the ledger use.
func (w *Webdav) Stat(ctx context.Context, storagePath string) (storagetypes.FileInfo, error) {
	fullPath, err := w.JoinStoragePath(storagePath)
	if err != nil {
		return storagetypes.FileInfo{}, err
	}
	info, err := w.client.Stat(ctx, fullPath)
	if err != nil {
		return storagetypes.FileInfo{}, err
	}
	info.Path = storagetypes.RelativeToBase(w.config.BasePath, fullPath)
	return info, nil
}

// Delete implements StorageDeleter. Collections are refused: a WebDAV DELETE on
// a collection removes the whole subtree by specification.
func (w *Webdav) Delete(ctx context.Context, storagePath string) error {
	fullPath, err := w.JoinStoragePath(storagePath)
	if err != nil {
		return err
	}
	if err := w.client.Delete(ctx, fullPath); err != nil {
		return fmt.Errorf("failed to delete %s: %w", storagePath, err)
	}
	return nil
}

// Copy implements StorageCopier.
func (w *Webdav) Copy(ctx context.Context, sourcePath, targetPath string, overwrite bool) (string, error) {
	return w.copyOrMove(ctx, w.client.Copy, sourcePath, targetPath, overwrite)
}

// Move implements StorageMover.
func (w *Webdav) Move(ctx context.Context, sourcePath, targetPath string, overwrite bool) (string, error) {
	return w.copyOrMove(ctx, w.client.Move, sourcePath, targetPath, overwrite)
}

func (w *Webdav) copyOrMove(
	ctx context.Context,
	op func(context.Context, string, string, bool) error,
	sourcePath, targetPath string,
	overwrite bool,
) (string, error) {
	source, err := w.JoinStoragePath(sourcePath)
	if err != nil {
		return "", err
	}
	target, err := w.JoinStoragePath(targetPath)
	if err != nil {
		return "", err
	}
	if source == target {
		return storagetypes.RelativeToBase(w.config.BasePath, target), nil
	}
	if err := w.client.MkDir(ctx, path.Dir(target)); err != nil {
		return "", fmt.Errorf("failed to create target directory: %w", err)
	}
	if err := op(ctx, source, target, overwrite); err != nil {
		return "", fmt.Errorf("failed to publish %s: %w", targetPath, err)
	}
	return storagetypes.RelativeToBase(w.config.BasePath, target), nil
}

// Close releases nothing: files are opened per call and the HTTP clients'
// idle connections are closed by Reload through CloseIdleConnections.
func (w *Webdav) Close() {
	if w.client == nil {
		return
	}
	w.client.CloseIdleConnections()
}
