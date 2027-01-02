package transfer

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/krau/SaveAny-Bot/core"
	"github.com/krau/SaveAny-Bot/pkg/enums/tasktype"
	"github.com/krau/SaveAny-Bot/pkg/storagetypes"
	"github.com/krau/SaveAny-Bot/storage"
	"github.com/rs/xid"
)

var _ core.Executable = (*Task)(nil)
var _ core.DestinationInfo = (*Task)(nil)

type TaskElement struct {
	ID            string
	SourceStorage storage.Storage
	SourcePath    string
	FileInfo      storagetypes.FileInfo
	TargetStorage storage.Storage
	TargetPath    string
}

type Task struct {
	// UserID is the users.id of the creating user; 0 (web API) disables
	// content dedup for this task. Persisted in TaskParams so resume
	// rebuilds keep the scope.
	UserID uint
	// OwnerID is the users.id of the user who requested this task. 0 means
	// ownerless (created by the API or a legacy row); only the resolved owner
	// may see those.
	OwnerID      uint
	ID           string
	ctx          context.Context
	elems        []TaskElement
	Progress     ProgressTracker
	IgnoreErrors bool
	uploaded     atomic.Int64
	totalSize    int64
	processing   map[string]TaskElementInfo
	processingMu sync.RWMutex
	failed       map[string]error
	skipped      map[string]bool
}

// markSkipped records a policy skip so ItemResults can report it.
func (t *Task) markSkipped(id string) {
	t.processingMu.Lock()
	t.skipped[id] = true
	t.processingMu.Unlock()
}

// Title implements core.Executable.
func (t *Task) Title() string {
	return fmt.Sprintf("[%s](%d files/%.2fMB)", t.Type(), len(t.elems), float64(t.totalSize)/(1024*1024))
}

// Type implements core.Executable.
func (t *Task) Type() tasktype.TaskType {
	return tasktype.TaskTypeTransfer
}

// TaskID implements core.Executable.
func (t *Task) TaskID() string {
	return t.ID
}

func NewTaskElement(
	sourceStorage storage.Storage,
	fileInfo storagetypes.FileInfo,
	targetStorage storage.Storage,
	targetPath string,
) *TaskElement {
	id := xid.New().String()
	return &TaskElement{
		ID:            id,
		SourceStorage: sourceStorage,
		SourcePath:    fileInfo.Path,
		FileInfo:      fileInfo,
		TargetStorage: targetStorage,
		TargetPath:    targetPath,
	}
}

func NewTransferTask(
	id string,
	ctx context.Context,
	elems []TaskElement,
	progress ProgressTracker,
	ignoreErrors bool,
	ownerID uint,
) *Task {
	task := &Task{
		ID:       id,
		ctx:      ctx,
		elems:    elems,
		Progress: progress,
		OwnerID:  ownerID,
		uploaded: atomic.Int64{},
		totalSize: func() int64 {
			var total int64
			for _, elem := range elems {
				total += elem.FileInfo.Size
			}
			return total
		}(),
		processing:   make(map[string]TaskElementInfo),
		IgnoreErrors: ignoreErrors,
		failed:       make(map[string]error),
		skipped:      make(map[string]bool),
	}
	return task
}

// OwnerUserID implements core.OwnerInfo.
func (t *Task) OwnerUserID() uint { return t.OwnerID }

// DedupScope reports the users.id that scopes content dedup for this task. It
// is deliberately separate from OwnerID: ownership decides who may see or
// cancel the task, the dedup scope decides which ledger partition it writes to.
func (t *Task) DedupScope() uint { return t.UserID }
