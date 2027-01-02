package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/log"
	"github.com/krau/SaveAny-Bot/common/utils/tgutil"
	"github.com/krau/SaveAny-Bot/config"
	"github.com/krau/SaveAny-Bot/database"
	pkgstoragetypes "github.com/krau/SaveAny-Bot/pkg/storagetypes"
	"github.com/krau/SaveAny-Bot/storage"
)

// StorageFileEntry is one row of a storage listing, with the actions that row
// actually supports. The console hides a button rather than letting a click
// fail: a directory has no delete, and a Telegram ledger row without a recorded
// message id cannot be changed at all.
type StorageFileEntry struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	IsDir     bool   `json:"is_dir"`
	ModTime   string `json:"mod_time,omitempty"`
	CanDelete bool   `json:"can_delete"`
	CanCopy   bool   `json:"can_copy"`
	CanMove   bool   `json:"can_move"`
}

// StorageFilesResponse is the listing envelope. Capabilities describe the
// backend; the per-row flags describe what the console may offer for a row.
type StorageFilesResponse struct {
	StorageID    uint                  `json:"storage_id"`
	StorageName  string                `json:"storage_name"`
	Path         string                `json:"path"`
	Entries      []StorageFileEntry    `json:"entries"`
	Total        int64                 `json:"total"`
	Limit        int                   `json:"limit"`
	Offset       int                   `json:"offset"`
	Capabilities storage.CapabilitySet `json:"capabilities"`
}

// StorageFileStatResponse describes one path.
type StorageFileStatResponse struct {
	StorageID    uint                  `json:"storage_id"`
	StorageName  string                `json:"storage_name"`
	Entry        StorageFileEntry      `json:"entry"`
	Capabilities storage.CapabilitySet `json:"capabilities"`
}

// StorageFileOperationResponse reports where a copy or move landed.
type StorageFileOperationResponse struct {
	StorageID uint   `json:"storage_id"`
	Source    string `json:"source_path"`
	Target    string `json:"target_path"`
}

// StorageFileOperationInput is the body of the copy and move routes.
type StorageFileOperationInput struct {
	SourcePath string `json:"source_path"`
	TargetPath string `json:"target_path"`
	Overwrite  bool   `json:"overwrite"`
}

// storageFileLimits bounds one listing page.
const (
	storageFileDefaultLimit = 100
	storageFileMaxLimit     = 500
)

// storageForFiles resolves the storage of a request and answers the error
// itself when it cannot.
func (s *server) storageForFiles(w http.ResponseWriter, r *http.Request) (storage.Storage, uint, bool) {
	id64, err := strconv.ParseUint(r.PathValue("storage_id"), 10, 64)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "invalid_request", "invalid storage id")
		return nil, 0, false
	}
	// The console has no Telegram client of its own; a ledger-backed backend
	// needs one to act on the chat, so the shared client context is attached
	// when it exists.
	ctx := r.Context()
	if clientCtx, err := getClientContext(); err == nil {
		ctx = tgutil.ExtWithContext(ctx, clientCtx)
	}
	st, err := storage.GetStorageByID(ctx, uint(id64))
	if err != nil {
		WriteError(w, http.StatusNotFound, "storage_not_found", err.Error())
		return nil, 0, false
	}
	return st, uint(id64), true
}

// mapStorageError translates the storage contract into the documented status
// codes.
func mapStorageError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, storage.ErrNotSupported), errors.Is(err, storage.ErrAmbiguousPath):
		WriteError(w, http.StatusNotImplemented, "not_supported", err.Error())
	case errors.Is(err, os.ErrNotExist):
		WriteError(w, http.StatusNotFound, "file_not_found", err.Error())
	case errors.Is(err, storage.ErrDirectory), errors.Is(err, pkgstoragetypes.ErrPathEscape):
		WriteError(w, http.StatusBadRequest, "invalid_path", err.Error())
	case errors.Is(err, storage.ErrTargetExists), errors.Is(err, pkgstoragetypes.ErrAlreadyExists):
		WriteError(w, http.StatusConflict, "target_exists", err.Error())
	default:
		WriteError(w, http.StatusBadGateway, "storage_operation_failed", err.Error())
	}
}

func (s *server) listStorageFiles(w http.ResponseWriter, r *http.Request) {
	st, storageID, ok := s.storageForFiles(w, r)
	if !ok {
		return
	}
	query := r.URL.Query()
	dirPath := query.Get("path")
	limit, offset := storageFilePage(query)
	caps := storage.CapabilitiesOf(st)
	if !caps.List {
		WriteError(w, http.StatusNotImplemented, "not_supported", "this storage cannot list files")
		return
	}
	entries := make([]StorageFileEntry, 0, limit)
	var total int64
	if pager, ok := st.(interface {
		ListFilesPage(context.Context, string, int, int) ([]pkgstoragetypes.FileInfo, int64, error)
	}); ok {
		infos, count, err := pager.ListFilesPage(r.Context(), dirPath, limit, offset)
		if err != nil {
			mapStorageError(w, err)
			return
		}
		total = count
		for _, info := range infos {
			entries = append(entries, s.storageFileEntry(r.Context(), st, caps, info))
		}
	} else {
		listable := st.(storage.StorageListable)
		infos, err := listable.ListFiles(r.Context(), dirPath)
		if err != nil {
			mapStorageError(w, err)
			return
		}
		total = int64(len(infos))
		for index, info := range infos {
			if index < offset {
				continue
			}
			if len(entries) >= limit {
				break
			}
			entries = append(entries, s.storageFileEntry(r.Context(), st, caps, info))
		}
	}
	WriteJSON(w, http.StatusOK, StorageFilesResponse{
		StorageID:    storageID,
		StorageName:  st.Name(),
		Path:         dirPath,
		Entries:      entries,
		Total:        total,
		Limit:        limit,
		Offset:       offset,
		Capabilities: caps,
	})
}

// storageFileEntry builds one row, adding the per-file action flags.
func (s *server) storageFileEntry(ctx context.Context, st storage.Storage, caps storage.CapabilitySet, info pkgstoragetypes.FileInfo) StorageFileEntry {
	entry := StorageFileEntry{
		Name:    info.Name,
		Path:    info.Path,
		Size:    info.Size,
		IsDir:   info.IsDir,
		CanCopy: caps.Copy,
		CanMove: caps.Move,
	}
	if !info.ModTime.IsZero() {
		entry.ModTime = info.ModTime.UTC().Format(time.RFC3339)
	}
	entry.CanDelete = caps.Delete
	if info.IsDir {
		// Directory deletes are refused unless the backend implements the
		// recursive variant, and no backend does in this release.
		entry.CanDelete = caps.RecursiveDelete
		entry.CanCopy = false
		entry.CanMove = false
	}
	if info.IsDir || !(entry.CanDelete || entry.CanCopy || entry.CanMove) {
		return entry
	}
	if checker, ok := st.(interface {
		CanMutate(context.Context, string) (bool, error)
	}); ok {
		canMutate, err := checker.CanMutate(ctx, info.Path)
		if err != nil {
			log.FromContext(ctx).Warnf("Failed to check mutability of %s: %v", info.Path, err)
		} else if !canMutate {
			// A Telegram ledger row without a message id is readable only.
			entry.CanDelete = false
			entry.CanCopy = false
			entry.CanMove = false
		}
	}
	return entry
}

func (s *server) statStorageFile(w http.ResponseWriter, r *http.Request) {
	st, storageID, ok := s.storageForFiles(w, r)
	if !ok {
		return
	}
	filePath := r.URL.Query().Get("path")
	if strings.TrimSpace(filePath) == "" {
		WriteError(w, http.StatusBadRequest, "invalid_path", "path is required")
		return
	}
	caps := storage.CapabilitiesOf(st)
	if !caps.Stat {
		WriteError(w, http.StatusNotImplemented, "not_supported", "this storage cannot stat files")
		return
	}
	info, err := storage.Stat(r.Context(), st, filePath)
	if err != nil {
		mapStorageError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, StorageFileStatResponse{
		StorageID:    storageID,
		StorageName:  st.Name(),
		Entry:        s.storageFileEntry(r.Context(), st, caps, info),
		Capabilities: caps,
	})
}

func (s *server) deleteStorageFile(w http.ResponseWriter, r *http.Request) {
	if !s.requireExplicitAPIToken(w) {
		return
	}
	st, storageID, ok := s.storageForFiles(w, r)
	if !ok {
		return
	}
	filePath := r.URL.Query().Get("path")
	if strings.TrimSpace(filePath) == "" {
		WriteError(w, http.StatusBadRequest, "invalid_path", "path is required")
		return
	}
	err := storage.Delete(r.Context(), st, filePath)
	s.auditStorageOperation(r, "delete", st, storageID, filePath, "", err)
	if err != nil {
		mapStorageError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, StorageFileOperationResponse{StorageID: storageID, Source: filePath})
}

func (s *server) copyStorageFile(w http.ResponseWriter, r *http.Request) {
	s.storageFileTransfer(w, r, "copy")
}

func (s *server) moveStorageFile(w http.ResponseWriter, r *http.Request) {
	s.storageFileTransfer(w, r, "move")
}

func (s *server) storageFileTransfer(w http.ResponseWriter, r *http.Request, action string) {
	if !s.requireExplicitAPIToken(w) {
		return
	}
	st, storageID, ok := s.storageForFiles(w, r)
	if !ok {
		return
	}
	var in StorageFileOperationInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
		WriteError(w, http.StatusBadRequest, "invalid_request", "invalid request body")
		return
	}
	if strings.TrimSpace(in.SourcePath) == "" || strings.TrimSpace(in.TargetPath) == "" {
		WriteError(w, http.StatusBadRequest, "invalid_path", "source_path and target_path are required")
		return
	}
	var (
		target string
		err    error
	)
	if action == "copy" {
		target, err = storage.Copy(r.Context(), st, in.SourcePath, in.TargetPath, in.Overwrite)
	} else {
		target, err = storage.Move(r.Context(), st, in.SourcePath, in.TargetPath, in.Overwrite)
	}
	s.auditStorageOperation(r, action, st, storageID, in.SourcePath, in.TargetPath, err)
	if err != nil {
		mapStorageError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, StorageFileOperationResponse{
		StorageID: storageID,
		Source:    in.SourcePath,
		Target:    target,
	})
}

// requireExplicitAPIToken closes the destructive storage routes unless the
// operator configured a token. The process-generated token is not enough: it is
// printed at boot and lives in the browser session, so a stray call could not be
// distinguished from an operator action.
func (s *server) requireExplicitAPIToken(w http.ResponseWriter) bool {
	if s.configuredAPIToken() != "" {
		return true
	}
	WriteError(w, http.StatusForbidden, "not_configured",
		"destructive storage operations require an explicit web.api_token")
	return false
}

// configuredAPIToken returns the operator-set token from web.api_token. It falls
// back to the live config when no settings service is wired, so the gate reads
// the same value in every deployment shape.
func (s *server) configuredAPIToken() string {
	if s.deps.Settings != nil {
		return strings.TrimSpace(s.deps.Settings.Config().Web.APIToken)
	}
	return strings.TrimSpace(config.C().Web.APIToken)
}

// auditStorageOperation records every destructive call: the credential kind, the
// storage, the paths and the outcome.
func (s *server) auditStorageOperation(
	r *http.Request,
	action string,
	st storage.Storage,
	storageID uint,
	source, target string,
	operationErr error,
) {
	credential := "session"
	if s.apiTokenAuthenticated(r) {
		credential = "api_token"
	}
	fields := []any{
		"action", action,
		"credential", credential,
		"storage_id", storageID,
		"storage", st.Name(),
		"storage_type", st.Type().String(),
		"source", source,
	}
	if target != "" {
		fields = append(fields, "target", target)
	}
	if operationErr != nil {
		log.Error("Storage operation failed", append(fields, "error", operationErr.Error())...)
		return
	}
	log.Info("Storage operation", fields...)
}

// apiTokenAuthenticated reports whether the request carried the configured API
// token rather than a console session cookie.
func (s *server) apiTokenAuthenticated(r *http.Request) bool {
	header := r.Header.Get("Authorization")
	if len(header) <= 7 || !strings.EqualFold(header[:7], "Bearer ") {
		return false
	}
	token := strings.TrimSpace(header[7:])
	configured := s.configuredAPIToken()
	return configured != "" && s.validToken(token) && token == configured
}

// storageFilePage parses and bounds the paging query.
func storageFilePage(query map[string][]string) (int, int) {
	limit := storageFileDefaultLimit
	offset := 0
	if raw := firstQueryValue(query, "limit"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			limit = min(parsed, storageFileMaxLimit)
		}
	}
	if raw := firstQueryValue(query, "offset"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed >= 0 {
			offset = parsed
		}
	}
	return limit, offset
}

func firstQueryValue(query map[string][]string, key string) string {
	values := query[key]
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

// purgeStorageLedgers drops the bookkeeping rows of a storage that is about to
// be deleted, so the tables cannot accumulate rows pointing at nothing.
func purgeStorageLedgers(ctx context.Context, storageID uint) {
	if _, err := database.PurgeFileMoveIntentsByStorage(ctx, storageID); err != nil {
		log.FromContext(ctx).Warnf("Failed to purge move intents for storage %d: %v", storageID, err)
	}
}
