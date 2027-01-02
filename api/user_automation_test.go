package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/krau/SaveAny-Bot/database"
)

// withAutomationTestDB opens a database with one user and one storage and
// returns their ids.
func withAutomationTestDB(t *testing.T) (userID, storageID uint) {
	t.Helper()
	database.Init(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := database.CreateUser(t.Context(), 1001); err != nil {
		t.Fatal(err)
	}
	user, err := database.GetUserByChatID(t.Context(), 1001)
	if err != nil {
		t.Fatal(err)
	}
	record := &database.StorageRecord{
		Name:       "local",
		Type:       "local",
		Enable:     true,
		ConfigJSON: `{"base_path":"data"}`,
	}
	if err := database.CreateStorageRecord(t.Context(), record); err != nil {
		t.Fatal(err)
	}
	return user.ID, record.ID
}

func userAutomationRequest(t *testing.T, method, body string, userID uint) *http.Request {
	t.Helper()
	req := httptest.NewRequest(method, "/", strings.NewReader(body))
	req.SetPathValue("id", strconv.FormatUint(uint64(userID), 10))
	return req
}

func TestCreateUserDirRejectsTraversal(t *testing.T) {
	userID, storageID := withAutomationTestDB(t)
	server := new(server)
	for _, path := range []string{
		"albums/../etc",
		`albums\..\etc`,
		"a/b/../../../c",
	} {
		body := fmt.Sprintf(`{"storage_id":%d,"path":%q}`, storageID, path)
		recorder := httptest.NewRecorder()
		server.createUserDir(recorder, userAutomationRequest(t, http.MethodPost, body, userID))
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("path %q status = %d, want 400 (%s)", path, recorder.Code, recorder.Body.String())
		}
	}
	dirs, err := database.GetUserDirs(t.Context(), userID)
	if err != nil {
		t.Fatal(err)
	}
	if len(dirs) != 0 {
		t.Fatalf("dirs = %+v, want none stored for a rejected path", dirs)
	}
}

func TestCreateUserDirStoresNormalizedPath(t *testing.T) {
	userID, storageID := withAutomationTestDB(t)
	server := new(server)
	body := fmt.Sprintf(`{"storage_id":%d,"path":%q}`, storageID, `albums\2026`)
	recorder := httptest.NewRecorder()
	server.createUserDir(recorder, userAutomationRequest(t, http.MethodPost, body, userID))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 (%s)", recorder.Code, recorder.Body.String())
	}
	dirs, err := database.GetUserDirs(t.Context(), userID)
	if err != nil {
		t.Fatal(err)
	}
	if len(dirs) != 1 || dirs[0].Path != "albums/2026" {
		t.Fatalf("dirs = %+v, want a single albums/2026 entry", dirs)
	}
}

func TestCreateUserRuleRejectsTraversal(t *testing.T) {
	userID, _ := withAutomationTestDB(t)
	server := new(server)
	payload, err := json.Marshal(map[string]any{
		"type":     "file-name-regex",
		"content":  `\.mp4$`,
		"dir_path": "../outside",
	})
	if err != nil {
		t.Fatal(err)
	}
	recorder := httptest.NewRecorder()
	server.createUserRule(recorder, userAutomationRequest(t, http.MethodPost, string(payload), userID))
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (%s)", recorder.Code, recorder.Body.String())
	}
	rules, err := database.GetRulesByUserID(t.Context(), userID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 0 {
		t.Fatalf("rules = %+v, want none stored for a rejected path", rules)
	}
}
