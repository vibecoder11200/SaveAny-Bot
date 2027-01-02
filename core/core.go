package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/charmbracelet/log"
	"github.com/krau/SaveAny-Bot/config"
	"github.com/krau/SaveAny-Bot/database"
	"github.com/krau/SaveAny-Bot/pkg/enums/taskstatus"
	"github.com/krau/SaveAny-Bot/pkg/enums/tasktype"
	"github.com/krau/SaveAny-Bot/pkg/queue"
	"github.com/krau/SaveAny-Bot/pkg/taskevent"
	"github.com/krau/SaveAny-Bot/pkg/taskspec"
)

var (
	queueOnce     sync.Once
	queueInstance *queue.TaskQueue[Executable]
	workerWG      sync.WaitGroup

	taskSinkFactoryMu  sync.RWMutex
	taskSinkFactory    func(Executable) taskevent.Sink
	artifactCleanersMu sync.RWMutex
	artifactCleaners   = make(map[tasktype.TaskType]ArtifactCleaner)
)

// initQueue lazily creates the shared task queue.
func initQueue() *queue.TaskQueue[Executable] {
	queueOnce.Do(func() {
		queueInstance = queue.NewTaskQueue[Executable]()
	})
	return queueInstance
}

const (
	TaskSourceBot   = "bot"
	TaskSourceAPI   = "api"
	TaskSourceRetry = "retry"
)

type Executable interface {
	Type() tasktype.TaskType
	Title() string
	TaskID() string
	Execute(ctx context.Context) error
}

// DestinationInfo lets task records include the storage target for every
// creation path, including tasks started from Telegram handlers.
type DestinationInfo interface {
	StorageName() string
	StoragePath() string
}

// ParamSource exposes the creation parameters that a queued task needs to be
// rebuilt after a restart.
type ParamSource interface {
	TaskParams() (json.RawMessage, error)
}

// OwnerInfo reports the users.id of the user who requested a task. Ownership
// is separate from the dedup scope on purpose: a task saving into one user's
// storage may be requested by another (a group prompt, an admin action), and
// only ownership decides who may list or cancel it.
type OwnerInfo interface {
	OwnerUserID() uint
}

// ArtifactCleaner cleans up persisted or in-memory artifacts left by a
// terminated task. task may be nil when cleaning from a persisted record.
type ArtifactCleaner func(ctx context.Context, record *database.TaskRecord, task Executable)

func worker(ctx context.Context, qe *queue.TaskQueue[Executable], semaphore chan struct{}) {
	defer workerWG.Done()
	logger := log.FromContext(ctx)
	for {
		semaphore <- struct{}{}
		qtask, err := qe.Get()
		if err != nil {
			<-semaphore
			if !errors.Is(err, queue.ErrQueueClosed) {
				logger.Error("Failed to get task from queue:", err)
			}
			return
		}
		runTask(ctx, qtask)
		qe.Done(qtask.ID)
		cleanupAfterWorker(ctx, qtask)
		<-semaphore
	}
}

// cleanupAfterWorker closes the window where a cancellation lands after
// runTask persisted Queued (an interruption) but before the queue released
// the task: CancelTask sees IsRunning still true and skips its own artifact
// cleanup, so the worker must run it once the queue no longer owns the task.
// The call is idempotent for tasks that already cleaned up in runTask.
func cleanupAfterWorker(ctx context.Context, qtask *queue.Task[Executable]) {
	cleanupTerminalTask(context.WithoutCancel(ctx), qtask.ID, qtask.Data)
}

// coreStartTime anchors /status uptime. It is set once in Run; before
// that (tests, package init) it falls back to package initialization.
var coreStartTime = time.Now()

// StartTime reports when the task engine started.
func StartTime() time.Time { return coreStartTime }

func Run(ctx context.Context) {
	coreStartTime = time.Now()
	log.FromContext(ctx).Info("Start processing tasks...")
	semaphore := make(chan struct{}, config.C().Workers)
	q := initQueue()
	workers := config.C().Workers
	workerWG.Add(workers)
	for range workers {
		go worker(ctx, q, semaphore)
	}
}

// Close stops the queue and unblocks workers in Get.
func Close() {
	if q := initQueue(); q != nil {
		q.Close()
	}
}

// WaitWorkers waits up to timeout for all worker goroutines to exit.
func WaitWorkers(timeout time.Duration) bool {
	done := make(chan struct{})
	go func() {
		workerWG.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

func AddTask(ctx context.Context, task Executable) error {
	return AddTaskWithSource(ctx, task, TaskSourceBot)
}

// SetTaskSinkFactory installs the optional observer used for tasks started
// outside the API. The API task path registers its own sink with webhook data.
func SetTaskSinkFactory(factory func(Executable) taskevent.Sink) {
	taskSinkFactoryMu.Lock()
	taskSinkFactory = factory
	taskSinkFactoryMu.Unlock()
}

// RegisterArtifactCleaner registers a cleanup callback for terminated tasks of
// taskType. Passing nil clears any previously registered cleaner.
func RegisterArtifactCleaner(taskType tasktype.TaskType, cleaner ArtifactCleaner) {
	artifactCleanersMu.Lock()
	if cleaner == nil {
		delete(artifactCleaners, taskType)
	} else {
		artifactCleaners[taskType] = cleaner
	}
	artifactCleanersMu.Unlock()
}

func artifactCleanerFor(taskType tasktype.TaskType) ArtifactCleaner {
	artifactCleanersMu.RLock()
	cleaner := artifactCleaners[taskType]
	artifactCleanersMu.RUnlock()
	return cleaner
}

func taskSinkFor(task Executable, source string) taskevent.Sink {
	if source == TaskSourceAPI {
		return nil
	}
	taskSinkFactoryMu.RLock()
	factory := taskSinkFactory
	taskSinkFactoryMu.RUnlock()
	if factory == nil {
		return nil
	}
	return factory(task)
}

// AddTaskWithSource records the task before enqueueing it so every execution
// has a matching database row.
func AddTaskWithSource(ctx context.Context, task Executable, source string) error {
	logger := log.FromContext(ctx)
	sink := taskSinkFor(task, source)
	if sink != nil {
		ctx = taskevent.WithSink(ctx, sink)
	}
	ownerID := uint(0)
	if owner, ok := task.(OwnerInfo); ok {
		ownerID = owner.OwnerUserID()
	}
	record := &database.TaskRecord{
		TaskID:        task.TaskID(),
		Type:          task.Type().String(),
		Title:         task.Title(),
		Status:        taskstatus.Queued.String(),
		Source:        source,
		OwnerUserID:   ownerID,
		ParamsVersion: taskspec.Version,
	}
	if destination, ok := task.(DestinationInfo); ok {
		record.StorageName = destination.StorageName()
		record.StorageID = config.C().GetStorageIDByName(record.StorageName)
		record.Path = destination.StoragePath()
	}
	if source, ok := task.(ParamSource); ok {
		params, err := source.TaskParams()
		if err != nil {
			logger.Warnf("Failed to serialize params for task %s: %v", task.TaskID(), err)
		} else {
			record.Params = string(params)
		}
	}
	if err := database.CreateTaskRecord(ctx, record); err != nil {
		// The task record is the persistence boundary (resume, /history,
		// source attribution): a task running without its record would be
		// lost on restart while its side effects (dedup, notify) still
		// land — refuse the enqueue instead.
		logger.Errorf("Failed to create task record for %s: %v", task.TaskID(), err)
		if sink != nil {
			sink.Emit(taskevent.Event{TaskID: task.TaskID(), Phase: taskevent.PhaseDone, Err: err})
		}
		return fmt.Errorf("persist task record for %s: %w", task.TaskID(), err)
	}
	queued := queue.NewTask(ctx, task.TaskID(), task.Title(), task)
	queued.OwnerID = ownerID
	if err := initQueue().Add(queued); err != nil {
		if sink != nil {
			sink.Emit(taskevent.Event{TaskID: task.TaskID(), Phase: taskevent.PhaseDone, Err: err})
		}
		// The watch path advances its cursor only after a message resolves,
		// so a closed queue leaves the source message re-fetchable by the
		// next boot's catch-up. Keeping the record would let resume replay
		// the same message as well — two task IDs, no dedup row yet, one
		// double save. Upload records are worse: the handler removes staging
		// when the enqueue report fails, so a kept record can never succeed.
		if dbErr := database.DeleteTaskRecord(context.WithoutCancel(ctx), task.TaskID()); dbErr != nil {
			logger.Errorf("Failed to remove task record for %s: %v", task.TaskID(), dbErr)
		}
		return err
	}
	return nil
}

func EnrichTaskRecord(ctx context.Context, taskID, storageName, storagePath string) error {
	return database.UpdateTaskRecord(ctx, taskID, map[string]any{
		"storage_name": storageName,
		"storage_id":   config.C().GetStorageIDByName(storageName),
		"path":         storagePath,
	})
}

// IsTaskRunning reports whether the task is still being executed, including
// the window between cancellation and the worker persisting its results.
func IsTaskRunning(id string) bool {
	return initQueue().IsRunning(id)
}

// HasTask reports whether the task is known to the queue, queued or running.
func HasTask(id string) bool {
	return initQueue().Has(id)
}

// EnqueueExisting adds a rebuilt task without creating another record. The
// progress sink factory is attached so the web console still tracks it, and
// the owner is taken from the record being resumed so a restart does not widen
// who can see the task.
func EnqueueExisting(ctx context.Context, task Executable, ownerID uint) error {
	if sink := taskSinkFor(task, TaskSourceBot); sink != nil {
		ctx = taskevent.WithSink(ctx, sink)
	}
	queued := queue.NewTask(ctx, task.TaskID(), task.Title(), task)
	queued.OwnerID = ownerID
	return initQueue().Add(queued)
}

func GetLength(ctx context.Context) int {
	if queueInstance == nil {
		return 0
	}
	return queueInstance.ActiveLength()
}

// ActiveTaskCount includes queued and running tasks regardless of cancellation.
func ActiveTaskCount() int {
	if queueInstance == nil {
		return 0
	}
	return queueInstance.ActiveCount()
}

func GetRunningTasks(ctx context.Context) []queue.TaskInfo {
	return queueInstance.RunningTasks()
}

func GetQueuedTasks(ctx context.Context) []queue.TaskInfo {
	return queueInstance.QueuedTasks()
}

// TaskOwner reports the users.id recorded for a queued or running task.
func TaskOwner(taskID string) (uint, bool) {
	if queueInstance == nil {
		return 0, false
	}
	return queueInstance.Owner(taskID)
}
