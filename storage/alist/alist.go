package alist

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/log"
	config "github.com/krau/SaveAny-Bot/config/storage"
	"github.com/krau/SaveAny-Bot/pkg/enums/ctxkey"
	storenum "github.com/krau/SaveAny-Bot/pkg/enums/storage"
	"github.com/krau/SaveAny-Bot/pkg/storagetypes"
	"github.com/rs/xid"
	"golang.org/x/sync/singleflight"
)

type Alist struct {
	// publishMu serializes the candidate re-check and publish rename, so two
	// saves in this process cannot both claim the same name.
	publishMu    sync.Mutex
	client       *http.Client
	uploadClient *http.Client
	tokenMu      sync.RWMutex
	token        string
	lastLoginAt  time.Time
	tokenFlight  singleflight.Group
	baseURL      string
	loginInfo    *loginRequest
	config       config.AlistStorageConfig
	logger       *log.Logger
	cancel       context.CancelFunc
}

// authHeader returns the current token for use in API requests.
func (a *Alist) authHeader() string {
	a.tokenMu.RLock()
	defer a.tokenMu.RUnlock()
	return a.token
}

func (a *Alist) Init(ctx context.Context, cfg config.StorageConfig) error {
	alistConfig, ok := cfg.(*config.AlistStorageConfig)
	if !ok {
		return fmt.Errorf("failed to cast alist config")
	}
	if err := alistConfig.Validate(); err != nil {
		return err
	}
	a.config = *alistConfig
	a.baseURL = alistConfig.URL
	a.client = getHTTPClient(metadataResponseHeaderTimeout)
	a.uploadClient = getHTTPClient(time.Duration(alistConfig.UploadResponseHeaderTimeout) * time.Second)
	a.logger = log.FromContext(ctx).WithPrefix(fmt.Sprintf("alist[%s]", alistConfig.Name))

	if alistConfig.Token != "" {
		a.tokenMu.Lock()
		a.token = alistConfig.Token
		a.tokenMu.Unlock()
		tokenCtx, cancel := context.WithTimeout(ctx, 1*time.Minute)
		defer cancel()
		req, err := http.NewRequestWithContext(tokenCtx, http.MethodGet, a.baseURL+"/api/me", nil)
		if err != nil {
			return fmt.Errorf("failed to create request: %w", err)
		}
		req.Header.Set("Authorization", a.authHeader())

		resp, err := a.client.Do(req)
		if err != nil {
			return fmt.Errorf("failed to send request: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("failed to get alist user info: %s", resp.Status)
		}
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return fmt.Errorf("failed to read response body: %w", err)
		}
		var meResp meResponse
		if err := json.Unmarshal(body, &meResp); err != nil {
			return fmt.Errorf("failed to unmarshal me response: %w", err)
		}
		if meResp.Code != http.StatusOK {
			return fmt.Errorf("failed to get alist user info: %s", meResp.Message)
		}
		a.logger.Debugf("Logged in Alist as %s", meResp.Data.Username)
		return nil
	}
	a.loginInfo = &loginRequest{
		Username: alistConfig.Username,
		Password: alistConfig.Password,
	}

	if err := a.getToken(ctx); err != nil {
		return fmt.Errorf("failed to login to Alist: %w", err)
	}
	// The init login must not satisfy the refresh dedup window.
	a.tokenMu.Lock()
	a.lastLoginAt = time.Time{}
	a.tokenMu.Unlock()
	a.logger.Debug("Logged in to Alist")

	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	a.cancel = cancel
	go a.refreshToken(runCtx, *alistConfig)
	return nil
}

func (a *Alist) Close() {
	if a.cancel != nil {
		a.cancel()
	}
	// The token refresher stops with the context; the idle keep-alive
	// connections need to be released here or every reload leaves a few
	// goroutines behind until the transport's idle timeout.
	if a.client != nil {
		a.client.CloseIdleConnections()
	}
	if a.uploadClient != nil && a.uploadClient != a.client {
		a.uploadClient.CloseIdleConnections()
	}
}

// Test verifies that Alist answers an authenticated fs/get for the base path.
// A 404 still proves reachability and credentials (Save creates the path on
// demand), while an auth or transport failure is an error.
func (a *Alist) Test(ctx context.Context) error {
	fullPath, err := a.JoinStoragePath("")
	if err != nil {
		return err
	}
	if _, err := a.existsPathE(ctx, fullPath); err != nil {
		return fmt.Errorf("alist test failed: %w", err)
	}
	return nil
}

func (a *Alist) Type() storenum.StorageType {
	return storenum.Alist
}

func (a *Alist) Name() string {
	return a.config.Name
}

func (a *Alist) Save(ctx context.Context, reader io.Reader, storagePath string) error {
	_, err := a.SaveWithPath(ctx, reader, storagePath)
	return err
}

// SaveWithPath uploads a reader and reports the path it published. Without an
// explicit overwrite the bytes are staged beside the destination and published
// with a no-clobber rename: Alist's PUT always replaces, so the rename is the
// only way to keep two saves from overwriting each other. The re-check and the
// rename run under a process-wide lock, which closes the same-process race; a
// writer in another process can still land between the two calls.
func (a *Alist) SaveWithPath(ctx context.Context, reader io.Reader, storagePath string) (string, error) {
	a.logger.Infof("Saving file to %s", storagePath)
	requested, err := a.JoinStoragePath(storagePath)
	if err != nil {
		return "", err
	}
	if err := a.mkdirAll(ctx, path.Dir(requested)); err != nil {
		return "", fmt.Errorf("failed to create parent directories: %w", err)
	}
	if overwrite, _ := ctx.Value(ctxkey.OverwriteExisting).(bool); overwrite {
		if err := a.putAndConfirm(ctx, reader, requested); err != nil {
			return "", err
		}
		return storagetypes.RelativeToBase(a.config.BasePath, requested), nil
	}

	staging := path.Join(path.Dir(requested), "."+path.Base(requested)+".part-"+xid.New().String())
	published := false
	defer func() {
		if !published {
			a.removeStaged(ctx, staging)
		}
	}()
	if err := a.putAndConfirm(ctx, reader, staging); err != nil {
		return "", err
	}
	final, err := a.publishStaged(ctx, staging, requested)
	if err != nil {
		return "", err
	}
	published = true
	return storagetypes.RelativeToBase(a.config.BasePath, final), nil
}

// maxCandidateAttempts bounds how many names one save probes before giving up.
const maxCandidateAttempts = 100

// publishStaged renames the staged upload onto the first free candidate name.
// The existence re-check and the rename form one critical section, so two
// saves in this process can never pick the same name.
func (a *Alist) publishStaged(ctx context.Context, staging, requested string) (string, error) {
	candidate := requested
	for attempt := 0; attempt <= maxCandidateAttempts; attempt++ {
		a.publishMu.Lock()
		exists, err := a.existsPathE(ctx, candidate)
		if err == nil && !exists {
			rerr := a.renamePath(ctx, staging, candidate)
			a.publishMu.Unlock()
			if rerr != nil {
				return "", rerr
			}
			return candidate, nil
		}
		a.publishMu.Unlock()
		if err != nil {
			return "", err
		}
		candidate = nextCandidatePath(requested, attempt+1)
	}
	return "", fmt.Errorf("alist: no free path for %s after %d attempts", requested, maxCandidateAttempts)
}

// nextCandidatePath appends a numeric suffix before the extension.
func nextCandidatePath(fullPath string, attempt int) string {
	ext := path.Ext(fullPath)
	return fmt.Sprintf("%s_%d%s", strings.TrimSuffix(fullPath, ext), attempt, ext)
}

// putAndConfirm uploads and validates the response, refreshing the token once
// when the server rejects it.
func (a *Alist) putAndConfirm(ctx context.Context, reader io.Reader, target string) error {
	resp, err := a.putFile(ctx, reader, target)
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		status := resp.Status
		resp.Body.Close()
		// Token-only storage cannot refresh: surface the auth error.
		if a.loginInfo == nil {
			return fmt.Errorf("failed to save file to Alist: %s", status)
		}
		if err := a.getToken(ctx); err != nil {
			return fmt.Errorf("failed to refresh alist token: %w", err)
		}
		rs, seekable := reader.(io.ReadSeeker)
		if !seekable {
			a.logger.Warnf("Upload rejected with %s; reader is not seekable, cannot retry", status)
			return fmt.Errorf("failed to save file to Alist: %s (streaming reader cannot be replayed for retry)", status)
		}
		if _, err := rs.Seek(0, io.SeekStart); err != nil {
			return fmt.Errorf("failed to rewind reader before retry: %w", err)
		}
		a.logger.Info("Retrying upload with refreshed token")
		resp, err = a.putFile(ctx, reader, target)
		if err != nil {
			return err
		}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("failed to save file to Alist: %s", resp.Status)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("failed to read response body: %w", err)
	}

	var putResp putResponse
	if err := json.Unmarshal(body, &putResp); err != nil {
		return fmt.Errorf("failed to unmarshal put response: %w", err)
	}

	if putResp.Code != http.StatusOK {
		return fmt.Errorf("failed to save file to Alist: %d, %s", putResp.Code, putResp.Message)
	}

	return nil
}

// renamePath moves the staged upload onto its final name inside the same
// directory. The request asks for a non-overwriting rename, so a server that
// honours the flag refuses to replace a file another writer just published.
func (a *Alist) renamePath(ctx context.Context, from, to string) error {
	bodyBytes, err := json.Marshal(fsRenameRequest{Path: from, Name: path.Base(to), Overwrite: false})
	if err != nil {
		return fmt.Errorf("failed to marshal rename request: %w", err)
	}
	return a.renameRequest(ctx, bodyBytes)
}

func (a *Alist) renameRequest(ctx context.Context, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/api/fs/rename", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("failed to create rename request: %w", err)
	}
	req.Header.Set("Authorization", a.authHeader())
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		return fmt.Errorf("failed to send rename request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		if a.loginInfo == nil {
			return fmt.Errorf("failed to publish staged upload: %s", resp.Status)
		}
		if err := a.getToken(ctx); err != nil {
			return fmt.Errorf("failed to refresh alist token: %w", err)
		}
		return a.renameRequest(ctx, body)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("failed to publish staged upload: %s", resp.Status)
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("failed to read rename response: %w", err)
	}
	var simple fsSimpleResponse
	if err := json.Unmarshal(data, &simple); err != nil {
		return fmt.Errorf("failed to unmarshal rename response: %w", err)
	}
	if simple.Code != http.StatusOK {
		return fmt.Errorf("failed to publish staged upload: %d, %s", simple.Code, simple.Message)
	}
	return nil
}

// removeStaged drops a staged upload that never got published, so a failed
// save does not leave hidden files behind.
func (a *Alist) removeStaged(ctx context.Context, staging string) {
	bodyBytes, err := json.Marshal(fsRemoveRequest{Dir: path.Dir(staging), Names: []string{path.Base(staging)}})
	if err != nil {
		a.logger.Warnf("Failed to marshal remove request for %s: %v", staging, err)
		return
	}
	req, err := http.NewRequestWithContext(context.WithoutCancel(ctx), http.MethodPost, a.baseURL+"/api/fs/remove", bytes.NewReader(bodyBytes))
	if err != nil {
		a.logger.Warnf("Failed to create remove request for %s: %v", staging, err)
		return
	}
	req.Header.Set("Authorization", a.authHeader())
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		a.logger.Warnf("Failed to remove staged upload %s: %v", staging, err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		a.logger.Warnf("Failed to remove staged upload %s: %s", staging, resp.Status)
	}
}

func (a *Alist) putFile(ctx context.Context, reader io.Reader, storagePath string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, a.baseURL+"/api/fs/put", reader)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Authorization", a.authHeader())
	req.Header.Set("File-Path", url.PathEscape(storagePath))
	req.Header.Set("Content-Type", "application/octet-stream")
	if length := ctx.Value(ctxkey.ContentLength); length != nil {
		length, ok := length.(int64)
		if ok {
			req.ContentLength = length
		}
	}

	uploadClient := a.uploadClient
	if uploadClient == nil {
		uploadClient = a.client
	}
	resp, err := uploadClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	return resp, nil
}

func (a *Alist) JoinStoragePath(p string) (string, error) {
	fullPath, err := storagetypes.SecureJoin(a.config.BasePath, p)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(fullPath, "/") {
		fullPath = "/" + fullPath
	}
	return fullPath, nil
}

// mkdirAll creates the directory and any missing parents. Alist's upload API
// returns FileNotFound when the parent directory does not exist, so callers
// must ensure it before uploading. Existing directories are skipped.
func (a *Alist) mkdirAll(ctx context.Context, dirPath string) error {
	if dirPath == "" || dirPath == "/" || dirPath == "." {
		return nil
	}
	segments := strings.Split(strings.Trim(dirPath, "/"), "/")
	tokenRefreshed := false
	for i := range segments {
		current := "/" + strings.Join(segments[:i+1], "/")
		exists, err := a.existsPathE(ctx, current)
		if err != nil {
			return err
		}
		if exists {
			continue
		}
		status, code, message, err := a.mkdirRequest(ctx, current)
		if err != nil {
			return err
		}
		if (status == http.StatusUnauthorized || status == http.StatusForbidden) && !tokenRefreshed {
			// Stale token. Token-only storage cannot refresh; otherwise
			// re-login once and retry this segment (the probe above runs
			// again first, so an already-created directory is not an error).
			if a.loginInfo == nil {
				return fmt.Errorf("failed to create directory %s: %s", current, message)
			}
			if err := a.getToken(ctx); err != nil {
				return fmt.Errorf("failed to refresh alist token: %w", err)
			}
			tokenRefreshed = true
			exists, err := a.existsPathE(ctx, current)
			if err != nil {
				return err
			}
			if exists {
				continue
			}
			status, code, message, err = a.mkdirRequest(ctx, current)
			if err != nil {
				return err
			}
		}
		if status != http.StatusOK {
			return fmt.Errorf("failed to create directory %s: %s", current, message)
		}
		if code != http.StatusOK {
			// The directory may have been created by a concurrent upload
			// between the probe and the request.
			exists, err := a.existsPathE(ctx, current)
			if err != nil {
				return err
			}
			if exists {
				continue
			}
			return fmt.Errorf("failed to create directory %s: %d, %s", current, code, message)
		}
	}
	return nil
}

// mkdirRequest sends a single /api/fs/mkdir request and returns the HTTP
// status, the response body code and message.
func (a *Alist) mkdirRequest(ctx context.Context, p string) (int, int, string, error) {
	bodyBytes, err := json.Marshal(fsMkdirRequest{Path: p})
	if err != nil {
		return 0, 0, "", fmt.Errorf("failed to marshal request body: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/api/fs/mkdir", bytes.NewBuffer(bodyBytes))
	if err != nil {
		return 0, 0, "", fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Authorization", a.authHeader())
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		return 0, 0, "", fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, 0, resp.Status, nil
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, 0, "", fmt.Errorf("failed to read response body: %w", err)
	}
	var mkResp fsSimpleResponse
	if err := json.Unmarshal(data, &mkResp); err != nil {
		return 0, 0, "", fmt.Errorf("failed to unmarshal mkdir response: %w", err)
	}
	return resp.StatusCode, mkResp.Code, mkResp.Message, nil
}

func (a *Alist) Exists(ctx context.Context, storagePath string) (bool, error) {
	fullPath, err := a.JoinStoragePath(storagePath)
	if err != nil {
		return false, err
	}
	return a.existsPathE(ctx, fullPath)
}

func (a *Alist) existsPathE(ctx context.Context, storagePath string) (bool, error) {
	// POST  /api/fs/get
	/*
		body:
		{
		  "path": "/t",
		  "password": "",
		  "page": 1,
		  "per_page": 0,
		  "refresh": false
		}
	*/
	body := map[string]any{
		"path":     storagePath,
		"password": "",
	}
	bodyBytes, err := json.Marshal(body)
	if err != nil {
		return false, fmt.Errorf("failed to marshal request body: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/api/fs/get", bytes.NewBuffer(bodyBytes))
	if err != nil {
		return false, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Authorization", a.authHeader())
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		return false, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("failed to get file info: %s", resp.Status)
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return false, fmt.Errorf("failed to read response body: %w", err)
	}
	var fsGetResp fsGetResponse
	if err := json.Unmarshal(data, &fsGetResp); err != nil {
		return false, fmt.Errorf("failed to unmarshal fs get response: %w", err)
	}
	if fsGetResp.Code == http.StatusNotFound {
		return false, nil
	}
	if fsGetResp.Code != http.StatusOK {
		return false, fmt.Errorf("failed to get file info from Alist: %d, %s", fsGetResp.Code, fsGetResp.Message)
	}
	return true, nil
}

// postFS sends an authenticated /api/fs request and returns the API code and
// message. An expired token is refreshed once and the request retried, the same
// way the publish path behaves.
func (a *Alist) postFS(ctx context.Context, endpoint string, body []byte) (int, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/api/fs/"+endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, "", fmt.Errorf("failed to create %s request: %w", endpoint, err)
	}
	req.Header.Set("Authorization", a.authHeader())
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		return 0, "", fmt.Errorf("failed to send %s request: %w", endpoint, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		if a.loginInfo == nil {
			return 0, "", fmt.Errorf("alist %s: %s", endpoint, resp.Status)
		}
		if err := a.getToken(ctx); err != nil {
			return 0, "", fmt.Errorf("failed to refresh alist token: %w", err)
		}
		return a.postFSOnce(ctx, endpoint, body)
	}
	return a.decodeFSResponse(endpoint, resp)
}

// postFSOnce repeats a request after a token refresh without trying to refresh
// again, so a rejected credential fails instead of looping.
func (a *Alist) postFSOnce(ctx context.Context, endpoint string, body []byte) (int, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/api/fs/"+endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, "", fmt.Errorf("failed to create %s request: %w", endpoint, err)
	}
	req.Header.Set("Authorization", a.authHeader())
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		return 0, "", fmt.Errorf("failed to send %s request: %w", endpoint, err)
	}
	defer resp.Body.Close()
	return a.decodeFSResponse(endpoint, resp)
}

func (a *Alist) decodeFSResponse(endpoint string, resp *http.Response) (int, string, error) {
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, "", fmt.Errorf("failed to read %s response: %w", endpoint, err)
	}
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, "", fmt.Errorf("alist %s: %s", endpoint, resp.Status)
	}
	var simple fsSimpleResponse
	if err := json.Unmarshal(data, &simple); err != nil {
		return 0, "", fmt.Errorf("failed to unmarshal %s response: %w", endpoint, err)
	}
	return simple.Code, simple.Message, nil
}

// fsError maps an Alist API code to the storage contract: a missing source
// becomes os.ErrNotExist so callers can answer 404, everything else is a
// backend failure.
func (a *Alist) fsError(operation string, code int, message string) error {
	lower := strings.ToLower(message)
	if code == http.StatusNotFound || strings.Contains(lower, "not found") ||
		strings.Contains(lower, "not exist") || strings.Contains(lower, "不存在") {
		return fmt.Errorf("alist %s: %w: %s", operation, os.ErrNotExist, message)
	}
	return fmt.Errorf("alist %s failed: %d, %s", operation, code, message)
}

// Stat implements StorageStatter.
func (a *Alist) Stat(ctx context.Context, storagePath string) (storagetypes.FileInfo, error) {
	fullPath, err := a.JoinStoragePath(storagePath)
	if err != nil {
		return storagetypes.FileInfo{}, err
	}
	bodyBytes, err := json.Marshal(map[string]any{"path": fullPath, "password": ""})
	if err != nil {
		return storagetypes.FileInfo{}, fmt.Errorf("failed to marshal request body: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/api/fs/get", bytes.NewReader(bodyBytes))
	if err != nil {
		return storagetypes.FileInfo{}, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Authorization", a.authHeader())
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		return storagetypes.FileInfo{}, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return storagetypes.FileInfo{}, fmt.Errorf("failed to read response body: %w", err)
	}
	var getResp fsGetResponse
	if err := json.Unmarshal(data, &getResp); err != nil {
		return storagetypes.FileInfo{}, fmt.Errorf("failed to unmarshal fs get response: %w", err)
	}
	if resp.StatusCode == http.StatusNotFound || getResp.Code == http.StatusNotFound {
		return storagetypes.FileInfo{}, os.ErrNotExist
	}
	if getResp.Code != http.StatusOK {
		return storagetypes.FileInfo{}, a.fsError("stat", getResp.Code, getResp.Message)
	}
	var modTime time.Time
	if getResp.Data.Modified != "" {
		if parsed, err := time.Parse(time.RFC3339, getResp.Data.Modified); err == nil {
			modTime = parsed
		}
	}
	name := getResp.Data.Name
	if name == "" {
		name = path.Base(storagePath)
	}
	return storagetypes.FileInfo{
		Name:    name,
		Path:    storagetypes.RelativeToBase(a.config.BasePath, fullPath),
		Size:    getResp.Data.Size,
		IsDir:   getResp.Data.IsDir,
		ModTime: modTime,
	}, nil
}

// Delete implements StorageDeleter. Alist removes by listing names inside a
// directory, so the entry is stat'ed first and a directory is refused.
func (a *Alist) Delete(ctx context.Context, storagePath string) error {
	info, err := a.Stat(ctx, storagePath)
	if err != nil {
		return err
	}
	if info.IsDir {
		return fmt.Errorf("%w: %s", storagetypes.ErrDirectory, storagePath)
	}
	fullPath, err := a.JoinStoragePath(storagePath)
	if err != nil {
		return err
	}
	payload := fsRemoveRequest{Dir: path.Dir(fullPath), Names: []string{path.Base(fullPath)}}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal remove request: %w", err)
	}
	code, message, err := a.postFS(ctx, "remove", bodyBytes)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return a.fsError("delete", code, message)
	}
	return nil
}

// Copy implements StorageCopier.
func (a *Alist) Copy(ctx context.Context, sourcePath, targetPath string, overwrite bool) (string, error) {
	return a.copyOrMove(ctx, "copy", sourcePath, targetPath, overwrite)
}

// Move implements StorageMover.
func (a *Alist) Move(ctx context.Context, sourcePath, targetPath string, overwrite bool) (string, error) {
	return a.copyOrMove(ctx, "move", sourcePath, targetPath, overwrite)
}

// copyOrMove runs Alist's directory-pair copy or move. Alist addresses objects
// by name inside a directory and has no conditional create, so the target is
// probed first, replaced only when overwrite was requested, and renamed when the
// requested name differs from the source name.
func (a *Alist) copyOrMove(ctx context.Context, endpoint, sourcePath, targetPath string, overwrite bool) (string, error) {
	source, err := a.JoinStoragePath(sourcePath)
	if err != nil {
		return "", err
	}
	target, err := a.JoinStoragePath(targetPath)
	if err != nil {
		return "", err
	}
	if source == target {
		return storagetypes.RelativeToBase(a.config.BasePath, target), nil
	}
	info, err := a.Stat(ctx, sourcePath)
	if err != nil {
		return "", err
	}
	if info.IsDir {
		return "", fmt.Errorf("%w: %s", storagetypes.ErrDirectory, sourcePath)
	}
	targetExists, err := a.Exists(ctx, targetPath)
	if err != nil {
		return "", err
	}
	if targetExists {
		if !overwrite {
			return "", fmt.Errorf("%w: %s", storagetypes.ErrAlreadyExists, targetPath)
		}
		if err := a.Delete(ctx, targetPath); err != nil {
			return "", fmt.Errorf("failed to replace %s: %w", targetPath, err)
		}
	}
	targetDir := path.Dir(target)
	if err := a.mkdirAll(ctx, targetDir); err != nil {
		return "", err
	}
	payload := fsCopyMoveRequest{
		SrcDir: path.Dir(source),
		DstDir: targetDir,
		Names:  []string{path.Base(source)},
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("failed to marshal %s request: %w", endpoint, err)
	}
	code, message, err := a.postFS(ctx, endpoint, bodyBytes)
	if err != nil {
		return "", err
	}
	if code != http.StatusOK {
		return "", a.fsError(endpoint, code, message)
	}
	staged := path.Join(targetDir, path.Base(source))
	if path.Base(staged) != path.Base(target) {
		if err := a.renamePath(ctx, staged, target); err != nil {
			return "", fmt.Errorf("alist %s: object reached %s but renaming to %s failed: %w",
				endpoint, storagetypes.RelativeToBase(a.config.BasePath, staged), targetPath, err)
		}
	}
	return storagetypes.RelativeToBase(a.config.BasePath, target), nil
}

// Impl StorageCannotStream interface
func (a *Alist) CannotStream() string {
	return "Alist does not support chunked transfer encoding"
}

// ListFiles implements StorageListable interface
func (a *Alist) ListFiles(ctx context.Context, dirPath string) ([]storagetypes.FileInfo, error) {
	a.logger.Debugf("Listing files in directory: %s", dirPath)

	fullDirPath, err := a.JoinStoragePath(dirPath)
	if err != nil {
		return nil, err
	}
	reqBody := fsListRequest{
		Path:     fullDirPath,
		Password: "",
		Page:     1,
		PerPage:  0, // 0 means all files
		Refresh:  false,
	}

	bodyBytes, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal request body: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/api/fs/list", bytes.NewBuffer(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Authorization", a.authHeader())
	req.Header.Set("Content-Type", "application/json")

	resp, err := a.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to list files: %s", resp.Status)
	}

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}

	var listResp fsListResponse
	if err := json.Unmarshal(data, &listResp); err != nil {
		return nil, fmt.Errorf("failed to unmarshal list response: %w", err)
	}

	if listResp.Code != http.StatusOK {
		return nil, fmt.Errorf("failed to list files: %d, %s", listResp.Code, listResp.Message)
	}

	files := make([]storagetypes.FileInfo, 0, len(listResp.Data.Content))
	for _, item := range listResp.Data.Content {
		// Parse modified time; log failures but keep zero value on error.
		var modTime time.Time
		if item.Modified != "" {
			parsedTime, err := time.Parse(time.RFC3339, item.Modified)
			if err != nil {
				a.logger.With(
					"path", path.Join(dirPath, item.Name),
					"modified_raw", item.Modified,
				).Warnf("failed to parse modified time for file")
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

	a.logger.Debugf("Found %d files in directory %s", len(files), dirPath)
	return files, nil
}

// OpenFile implements StorageReadable interface
func (a *Alist) OpenFile(ctx context.Context, filePath string) (io.ReadCloser, int64, error) {
	a.logger.Debugf("Opening file: %s", filePath)

	fullFilePath, err := a.JoinStoragePath(filePath)
	if err != nil {
		return nil, 0, err
	}
	reqBody := map[string]any{
		"path":     fullFilePath,
		"password": "",
	}

	bodyBytes, err := json.Marshal(reqBody)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to marshal request body: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/api/fs/get", bytes.NewBuffer(bodyBytes))
	if err != nil {
		return nil, 0, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Authorization", a.authHeader())
	req.Header.Set("Content-Type", "application/json")

	resp, err := a.client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("failed to get file info: %s", resp.Status)
	}

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to read response body: %w", err)
	}

	var getResp fsGetResponse
	if err := json.Unmarshal(data, &getResp); err != nil {
		return nil, 0, fmt.Errorf("failed to unmarshal get response: %w", err)
	}

	if getResp.Code != http.StatusOK {
		return nil, 0, fmt.Errorf("failed to get file info: %d, %s", getResp.Code, getResp.Message)
	}

	if getResp.Data.IsDir {
		return nil, 0, fmt.Errorf("path is a directory, not a file")
	}

	downloadURL := getResp.Data.RawURL
	if downloadURL == "" {
		downloadURL = a.baseURL + "/d" + filePath
	}

	downloadReq, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to create download request: %w", err)
	}

	downloadResp, err := a.client.Do(downloadReq)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to download file: %w", err)
	}

	if downloadResp.StatusCode != http.StatusOK {
		downloadResp.Body.Close()
		return nil, 0, fmt.Errorf("failed to download file: %s", downloadResp.Status)
	}

	a.logger.Debugf("Opened file %s, size: %d bytes", filePath, getResp.Data.Size)
	return downloadResp.Body, getResp.Data.Size, nil
}
