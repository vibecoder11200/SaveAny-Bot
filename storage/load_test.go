package storage

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	storcfg "github.com/krau/SaveAny-Bot/config/storage"
	storenum "github.com/krau/SaveAny-Bot/pkg/enums/storage"
)

type countingStorage struct {
	name   string
	closed atomic.Int32
}

func (c *countingStorage) Init(context.Context, storcfg.StorageConfig) error { return nil }
func (c *countingStorage) Type() storenum.StorageType                        { return storenum.Local }
func (c *countingStorage) Name() string                                      { return c.name }
func (c *countingStorage) Save(context.Context, io.Reader, string) error     { return nil }
func (c *countingStorage) Exists(context.Context, string) (bool, error)      { return false, nil }
func (c *countingStorage) Close()                                            { c.closed.Add(1) }

func resetRetired(t *testing.T) {
	t.Helper()
	grace := retiredGrace
	retiredMu.Lock()
	retired = nil
	retiredMu.Unlock()
	t.Cleanup(func() {
		retiredGrace = grace
		retiredMu.Lock()
		retired = nil
		retiredMu.Unlock()
	})
}

func TestSweepRetiredClosesOnlyExpiredGenerations(t *testing.T) {
	resetRetired(t)
	retiredGrace = time.Minute
	now := time.Now()
	fresh := &countingStorage{name: "fresh"}
	stale := &countingStorage{name: "stale"}
	retireGeneration(map[string]Storage{"stale": stale}, now.Add(-2*time.Minute))
	retireGeneration(map[string]Storage{"fresh": fresh}, now)

	sweepRetired(now)
	if got := stale.closed.Load(); got != 1 {
		t.Fatalf("expired generation closed %d times, want 1", got)
	}
	if got := fresh.closed.Load(); got != 0 {
		t.Fatalf("generation inside its grace period was closed %d times", got)
	}

	sweepRetired(now.Add(2 * time.Minute))
	if got := fresh.closed.Load(); got != 1 {
		t.Fatalf("drained generation closed %d times, want 1", got)
	}
	// A second sweep must not close an already retired generation again.
	sweepRetired(now.Add(3 * time.Minute))
	if got := fresh.closed.Load(); got != 1 {
		t.Fatalf("generation closed %d times after a second sweep, want 1", got)
	}
}

// settleGoroutines returns the lowest goroutine count seen within the budget,
// which filters out short-lived runtime helpers.
func settleGoroutines(budget time.Duration) int {
	deadline := time.Now().Add(budget)
	lowest := runtime.NumGoroutine()
	for time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		if n := runtime.NumGoroutine(); n < lowest {
			lowest = n
		}
	}
	return lowest
}

// TestReloadReleasesRetiredAlistRefreshers proves the leak is fixed: every
// initialized Alist storage starts a token-refresh goroutine, and a reload
// that never closed its predecessor leaked one per reload.
func TestReloadReleasesRetiredAlistRefreshers(t *testing.T) {
	resetRetired(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/auth/login" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if _, err := io.WriteString(w, `{"code":200,"message":"ok","data":{"token":"token"}}`); err != nil {
			t.Logf("write login response: %v", err)
		}
	}))
	t.Cleanup(server.Close)

	// Warm up the HTTP server's own goroutines before taking the baseline.
	baseline := settleGoroutines(200 * time.Millisecond)

	const reloads = 5
	for i := 0; i < reloads; i++ {
		st, err := NewStorage(context.Background(), &storcfg.AlistStorageConfig{
			BaseConfig: storcfg.BaseConfig{ID: uint(i + 1), Name: fmt.Sprintf("alist-%d", i), Type: "alist"},
			URL:        server.URL,
			Username:   "user",
			Password:   "pass",
			BasePath:   "/data",
			TokenExp:   3600,
		})
		if err != nil {
			t.Fatalf("reload %d: %v", i, err)
		}
		retireGeneration(map[string]Storage{st.Name(): st}, time.Now())
		sweepRetired(time.Now().Add(retiredGrace + time.Second))
	}

	if after := settleGoroutines(500 * time.Millisecond); after > baseline+2 {
		t.Fatalf("goroutines grew from %d to %d across %d reloads", baseline, after, reloads)
	}
}
