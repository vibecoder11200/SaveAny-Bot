package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/krau/SaveAny-Bot/database"
)

func withTasksTestDB(t *testing.T) {
	t.Helper()
	database.Init(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Error(err)
		}
	})
	for i, owner := range []uint{0, 0, 5} {
		record := &database.TaskRecord{
			TaskID:      "task-" + string(rune('a'+i)),
			Type:        "tgfiles",
			Title:       "file",
			Status:      "completed",
			Source:      "bot",
			OwnerUserID: owner,
		}
		if err := database.CreateTaskRecord(t.Context(), record); err != nil {
			t.Fatalf("create record: %v", err)
		}
	}
}

func listTasksFor(t *testing.T, query string) (status int, body map[string]any) {
	t.Helper()
	server := &server{}
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/tasks"+query, nil)
	server.listTasks(recorder, request)
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response %q: %v", recorder.Body.String(), err)
	}
	return recorder.Code, body
}

func listedOwnerIDs(t *testing.T, body map[string]any) []uint {
	t.Helper()
	raw, ok := body["tasks"].([]any)
	if !ok {
		t.Fatalf("response has no tasks array: %v", body)
	}
	owners := make([]uint, 0, len(raw))
	for _, entry := range raw {
		task, ok := entry.(map[string]any)
		if !ok {
			t.Fatalf("task entry is not an object: %v", entry)
		}
		owner, ok := task["owner_user_id"].(float64)
		if !ok {
			t.Fatalf("response task is missing owner_user_id: %v", task)
		}
		owners = append(owners, uint(owner))
	}
	return owners
}

// Omitting the parameter lists every owner; sending 0 selects the ownerless
// rows. The filter is a view, not an authorization boundary.
func TestListTasksOwnerFilterPresence(t *testing.T) {
	withTasksTestDB(t)

	status, body := listTasksFor(t, "")
	if status != http.StatusOK {
		t.Fatalf("status = %d, body %v", status, body)
	}
	if owners := listedOwnerIDs(t, body); len(owners) != 3 {
		t.Fatalf("unfiltered owners = %v, want all three rows", owners)
	}

	status, body = listTasksFor(t, "?"+url.Values{"owner_user_id": {"0"}}.Encode())
	if status != http.StatusOK {
		t.Fatalf("status = %d, body %v", status, body)
	}
	owners := listedOwnerIDs(t, body)
	if len(owners) != 2 {
		t.Fatalf("ownerless owners = %v, want the two ownerless rows", owners)
	}
	for _, owner := range owners {
		if owner != 0 {
			t.Fatalf("ownerless filter returned owner %d", owner)
		}
	}

	status, body = listTasksFor(t, "?owner_user_id=5")
	if status != http.StatusOK {
		t.Fatalf("status = %d, body %v", status, body)
	}
	owners = listedOwnerIDs(t, body)
	if len(owners) != 1 || owners[0] != 5 {
		t.Fatalf("owner 5 rows = %v, want one row", owners)
	}

	status, body = listTasksFor(t, "?owner_user_id=not-a-number")
	if status != http.StatusBadRequest {
		t.Fatalf("invalid owner_user_id status = %d, want 400 (%v)", status, body)
	}
}
