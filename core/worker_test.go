package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/krau/SaveAny-Bot/common/upload"
	"github.com/krau/SaveAny-Bot/config"
	"github.com/krau/SaveAny-Bot/database"
	"github.com/krau/SaveAny-Bot/pkg/enums/taskstatus"
	"github.com/krau/SaveAny-Bot/pkg/enums/tasktype"
	"github.com/krau/SaveAny-Bot/pkg/queue"
	"github.com/krau/SaveAny-Bot/pkg/taskspec"
	"github.com/rs/xid"
)

// TestAddTaskWithSourceRetainsRecordWhenQueueClosed proves the fork's
// shutdown corner: a queue.ErrQueueClosed keeps the TaskRecord so resume can
// re-enqueue the task, while any other Add failure deletes it.
func TestAddTaskWithSourceRetainsRecordWhenQueueClosed(t *testing.T) {
	ctx := t.Context()
	database.Init(ctx, filepath.Join(t.TempDir(), "retention.db"))
	t.Cleanup(func() { _ = database.Close() })

	q := initQueue()
	// The queue is process-global; reset the sync.Once so later tests in this
	// package get a fresh one instead of a closed queue.
	t.Cleanup(func() {
		queueOnce = sync.Once{}
		queueInstance = nil
	})
	q.Close()

	id := xid.New().String()
	task := &cleanerTestTask{id: id, typ: tasktype.TaskTypeTgfiles, run: func(context.Context) error { return nil }}
	if err := AddTaskWithSource(ctx, task, TaskSourceBot); !errors.Is(err, queue.ErrQueueClosed) {
		t.Fatalf("AddTaskWithSource = %v, want queue.ErrQueueClosed", err)
	}
	record, err := database.GetTaskRecord(ctx, id)
	if err != nil {
		t.Fatalf("task record dropped on ErrQueueClosed; restart recovery would lose the file: %v", err)
	}
	if record.Status != taskstatus.Queued.String() {
		t.Errorf("retained record status = %s, want queued", record.Status)
	}
	if err := database.DeleteTaskRecord(ctx, id); err != nil {
		t.Errorf("clean up task record: %v", err)
	}
}

// TestCancellationInInterruptedWindowCleansArtifacts reproduces the race the
// worker hook closes: runTask persists Queued when the task context is
// interrupted, a cancellation then transitions Queued->Cancelled while the
// queue still reports IsRunning, so CancelTask skips artifact cleanup; only
// the worker's post-Done cleanup removes the staging payload.
func TestCancellationInInterruptedWindowCleansArtifacts(t *testing.T) {
	ctx := t.Context()
	database.Init(ctx, filepath.Join(t.TempDir(), "interrupted-window.db"))
	t.Cleanup(func() { _ = database.Close() })

	oldCfg := config.C()
	cfg := oldCfg
	cfg.Temp.BasePath = t.TempDir()
	config.Set(cfg)
	t.Cleanup(func() { config.Set(oldCfg) })

	q := initQueue()
	id := xid.New().String()
	stagingRoot := filepath.Join(t.TempDir(), "web-upload")
	payload, err := upload.StagingPayloadPath(stagingRoot, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(payload), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(payload, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	params, err := json.Marshal(taskspec.Upload{StagingRoot: stagingRoot})
	if err != nil {
		t.Fatal(err)
	}
	if err := database.CreateTaskRecord(ctx, &database.TaskRecord{
		TaskID: id, Type: tasktype.TaskTypeUpload.String(), Status: taskstatus.Queued.String(), Params: string(params),
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		q.Done(id)
		_ = database.DeleteTaskRecord(ctx, id)
	})

	taskCtx, stop := context.WithCancel(t.Context())
	defer stop()
	task := &uploadLifecycleTask{
		id:  id,
		run: func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() },
	}
	if err := q.Add(queue.NewTask[Executable](taskCtx, id, id, task)); err != nil {
		t.Fatal(err)
	}
	qtask, err := q.Get()
	if err != nil {
		t.Fatal(err)
	}

	// Interruption: runTask persists Queued and returns while the queue still
	// lists the task as running.
	stop()
	runTask(ctx, qtask)
	if record, err := database.GetTaskRecord(ctx, id); err != nil || record.Status != taskstatus.Queued.String() {
		t.Fatalf("record after interruption = %+v, %v, want queued", record, err)
	}

	if err := CancelTask(ctx, id); err != nil {
		t.Fatalf("cancel queued-in-running-window task: %v", err)
	}
	if record, err := database.GetTaskRecord(ctx, id); err != nil || record.Status != taskstatus.Cancelled.String() {
		t.Fatalf("record after cancellation = %+v, %v, want cancelled", record, err)
	}
	// The window: CancelTask saw IsRunning and skipped cleanup.
	if _, err := os.Stat(payload); err != nil {
		t.Fatalf("staging already cleaned before the worker hook; window not reproduced: %v", err)
	}

	q.Done(id)
	cleanupAfterWorker(ctx, qtask)
	if _, err := os.Stat(payload); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staging payload survived the worker cleanup: %v", err)
	}

	// A second call (normal completion also reaches the hook) must stay a
	// no-op rather than fail on the missing directory.
	cleanupAfterWorker(ctx, qtask)
}
