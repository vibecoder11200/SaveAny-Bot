package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/krau/SaveAny-Bot/config"
	storageconfig "github.com/krau/SaveAny-Bot/config/storage"
	"github.com/krau/SaveAny-Bot/database"
	"github.com/krau/SaveAny-Bot/storage"
)

// withFilesTestStorage wires a local storage into the global config and registry,
// so the file routes resolve it the way a configured deployment does.
func withFilesTestStorage(t *testing.T, token string) {
	t.Helper()
	database.Init(t.Context(), filepath.Join(t.TempDir(), "files.db"))
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Error(err)
		}
	})
	base := t.TempDir()
	original := config.C()
	t.Cleanup(func() { config.Set(original) })
	cfg := config.C()
	cfg.Web.APIToken = token
	cfg.Storages = []storageconfig.StorageConfig{&storageconfig.LocalStorageConfig{
		BaseConfig: storageconfig.BaseConfig{ID: 9, Name: "files-local", Type: "local", Enable: true},
		BasePath:   base,
	}}
	config.Set(cfg)
	if errs := storage.Reload(t.Context()); len(errs) != 0 {
		t.Fatalf("reload storages: %v", errs)
	}
	t.Cleanup(func() {
		storage.CloseAll()
		cfg := config.C()
		cfg.Storages = nil
		config.Set(cfg)
	})
}

func seedStorageFiles(t *testing.T) {
	t.Helper()
	st, ok := storage.GetStorage("files-local")
	if !ok {
		t.Fatal("the test storage did not load")
	}
	for _, name := range []string{"docs/report.txt", "album/one.jpg"} {
		if err := st.Save(t.Context(), strings.NewReader("payload"), name); err != nil {
			t.Fatalf("save %s: %v", name, err)
		}
	}
}

func callStorageRoute(t *testing.T, handler func(*server, http.ResponseWriter, *http.Request), request *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	recorder := httptest.NewRecorder()
	handler(&server{}, recorder, request)
	return recorder
}

func TestDestructiveStorageRoutesRequireAnExplicitToken(t *testing.T) {
	withFilesTestStorage(t, "")
	seedStorageFiles(t)

	request := httptest.NewRequest(http.MethodDelete, "/api/v1/storages/9/files?path=docs/report.txt", nil)
	request.SetPathValue("storage_id", "9")
	recorder := callStorageRoute(t, func(s *server, w http.ResponseWriter, r *http.Request) {
		s.deleteStorageFile(w, r)
	}, request)

	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", recorder.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body["error"] != "not_configured" {
		t.Fatalf("error = %v, want not_configured", body["error"])
	}
	st, _ := storage.GetStorage("files-local")
	exists, err := st.Exists(t.Context(), "docs/report.txt")
	if err != nil {
		t.Fatalf("exists: %v", err)
	}
	if !exists {
		t.Fatal("the refused delete removed the file anyway")
	}
}

func TestDeleteStorageFileRemovesOneFile(t *testing.T) {
	withFilesTestStorage(t, "s3cret")
	seedStorageFiles(t)

	request := httptest.NewRequest(http.MethodDelete, "/api/v1/storages/9/files?path=docs/report.txt", nil)
	request.Header.Set("Authorization", "Bearer s3cret")
	request.SetPathValue("storage_id", "9")
	recorder := callStorageRoute(t, func(s *server, w http.ResponseWriter, r *http.Request) {
		s.deleteStorageFile(w, r)
	}, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s, want 200", recorder.Code, recorder.Body.String())
	}
	st, _ := storage.GetStorage("files-local")
	exists, err := st.Exists(t.Context(), "docs/report.txt")
	if err != nil {
		t.Fatalf("exists: %v", err)
	}
	if exists {
		t.Fatal("the file still exists after delete")
	}
	sibling, err := st.Exists(t.Context(), "album/one.jpg")
	if err != nil {
		t.Fatalf("exists sibling: %v", err)
	}
	if !sibling {
		t.Fatal("delete removed another file")
	}
}

func TestListStorageFilesReportsCapabilitiesAndRowActions(t *testing.T) {
	withFilesTestStorage(t, "")
	seedStorageFiles(t)

	request := httptest.NewRequest(http.MethodGet, "/api/v1/storages/9/files?path=", nil)
	request.SetPathValue("storage_id", "9")
	recorder := callStorageRoute(t, func(s *server, w http.ResponseWriter, r *http.Request) {
		s.listStorageFiles(w, r)
	}, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	var body StorageFilesResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !body.Capabilities.Delete || !body.Capabilities.Copy || !body.Capabilities.Move || !body.Capabilities.Stat {
		t.Fatalf("capabilities = %+v, want the local backend's full set", body.Capabilities)
	}
	if body.Capabilities.RecursiveDelete {
		t.Fatal("recursive delete is not supported by any backend in this release")
	}
	if len(body.Entries) == 0 || body.Total == 0 {
		t.Fatalf("listing = %+v, want entries", body)
	}
	for _, entry := range body.Entries {
		if entry.IsDir {
			if entry.CanDelete {
				t.Fatalf("directory %s offers a delete", entry.Path)
			}
			continue
		}
		if !entry.CanDelete || !entry.CanCopy || !entry.CanMove {
			t.Fatalf("file %s = %+v, want every action", entry.Path, entry)
		}
	}
}

func TestStatStorageFileMapsMissingAndEscapingPaths(t *testing.T) {
	withFilesTestStorage(t, "")
	seedStorageFiles(t)

	missing := httptest.NewRequest(http.MethodGet, "/api/v1/storages/9/files/stat?path=docs/missing.txt", nil)
	missing.SetPathValue("storage_id", "9")
	recorder := callStorageRoute(t, func(s *server, w http.ResponseWriter, r *http.Request) {
		s.statStorageFile(w, r)
	}, missing)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("missing status = %d body = %s, want 404", recorder.Code, recorder.Body.String())
	}

	escaping := httptest.NewRequest(http.MethodGet, "/api/v1/storages/9/files/stat?path=../outside.txt", nil)
	escaping.SetPathValue("storage_id", "9")
	recorder = callStorageRoute(t, func(s *server, w http.ResponseWriter, r *http.Request) {
		s.statStorageFile(w, r)
	}, escaping)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("escape status = %d body = %s, want 400", recorder.Code, recorder.Body.String())
	}
}

func TestCopyStorageFileReportsConflictsAndSuccess(t *testing.T) {
	withFilesTestStorage(t, "s3cret")
	seedStorageFiles(t)

	conflicting := httptest.NewRequest(http.MethodPost, "/api/v1/storages/9/files/copy",
		strings.NewReader(`{"source_path":"docs/report.txt","target_path":"album/one.jpg"}`))
	conflicting.Header.Set("Authorization", "Bearer s3cret")
	conflicting.SetPathValue("storage_id", "9")
	recorder := callStorageRoute(t, func(s *server, w http.ResponseWriter, r *http.Request) {
		s.copyStorageFile(w, r)
	}, conflicting)
	if recorder.Code != http.StatusConflict {
		t.Fatalf("conflict status = %d body = %s, want 409", recorder.Code, recorder.Body.String())
	}

	fresh := httptest.NewRequest(http.MethodPost, "/api/v1/storages/9/files/copy",
		strings.NewReader(`{"source_path":"docs/report.txt","target_path":"docs/copy.txt"}`))
	fresh.Header.Set("Authorization", "Bearer s3cret")
	fresh.SetPathValue("storage_id", "9")
	recorder = callStorageRoute(t, func(s *server, w http.ResponseWriter, r *http.Request) {
		s.copyStorageFile(w, r)
	}, fresh)
	if recorder.Code != http.StatusOK {
		t.Fatalf("copy status = %d body = %s, want 200", recorder.Code, recorder.Body.String())
	}
	var body StorageFileOperationResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Target != "docs/copy.txt" {
		t.Fatalf("target = %q, want docs/copy.txt", body.Target)
	}
}

func TestStorageFileRoutesReportUnknownStorages(t *testing.T) {
	withFilesTestStorage(t, "")
	request := httptest.NewRequest(http.MethodGet, "/api/v1/storages/404/files", nil)
	request.SetPathValue("storage_id", "404")
	recorder := callStorageRoute(t, func(s *server, w http.ResponseWriter, r *http.Request) {
		s.listStorageFiles(w, r)
	}, request)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", recorder.Code)
	}
}
