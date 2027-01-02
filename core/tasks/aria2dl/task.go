package aria2dl

import (
	"context"
	"fmt"
	"sync/atomic"

	"github.com/krau/SaveAny-Bot/core"
	"github.com/krau/SaveAny-Bot/pkg/aria2"
	"github.com/krau/SaveAny-Bot/pkg/enums/tasktype"
	"github.com/krau/SaveAny-Bot/storage"
)

var _ core.Executable = (*Task)(nil)
var _ core.DestinationInfo = (*Task)(nil)
var _ core.SkipReporter = (*Task)(nil)

type Task struct {
	// UserID is the users.id of the creating user; 0 (web API) disables
	// content dedup for this task. Persisted in TaskParams so resume
	// rebuilds keep the scope.
	UserID uint
	// OwnerID is the users.id of the user who requested this task. 0 means
	// ownerless (created by the API or a legacy row); only the resolved owner
	// may see those.
	OwnerID     uint
	ID          string
	ctx         context.Context
	GID         string
	URIs        []string
	Aria2Client *aria2.Client
	Storage     storage.Storage
	StorPath    string
	Progress    ProgressTracker

	// totalFiles counts the selected files handed to the storage;
	// skippedFiles counts those the content dedup dropped before any upload.
	totalFiles   atomic.Int64
	skippedFiles atomic.Int64
}

// SkippedFiles implements core.SkipReporter.
func (t *Task) SkippedFiles() (int, int) {
	return int(t.skippedFiles.Load()), int(t.totalFiles.Load())
}

// Title implements core.Executable.
func (t *Task) Title() string {
	return fmt.Sprintf("[%s](Aria2 GID:%s->%s:%s)", t.Type(), t.GID, t.Storage.Name(), t.StorPath)
}

func (t *Task) StorageName() string {
	if t.Storage == nil {
		return ""
	}
	return t.Storage.Name()
}

func (t *Task) StoragePath() string {
	return t.StorPath
}

// Type implements core.Executable.
func (t *Task) Type() tasktype.TaskType {
	return tasktype.TaskTypeAria2
}

// TaskID implements core.Executable.
func (t *Task) TaskID() string {
	return t.ID
}

func NewTask(
	id string,
	ctx context.Context,
	gid string,
	uris []string,
	aria2Client *aria2.Client,
	stor storage.Storage,
	storPath string,
	progressTracker ProgressTracker,
	ownerID uint,
) *Task {
	return &Task{
		ID:          id,
		ctx:         ctx,
		GID:         gid,
		URIs:        uris,
		Aria2Client: aria2Client,
		Storage:     stor,
		StorPath:    storPath,
		Progress:    progressTracker,
		OwnerID:     ownerID,
	}
}

// OwnerUserID implements core.OwnerInfo.
func (t *Task) OwnerUserID() uint { return t.OwnerID }

// DedupScope reports the users.id that scopes content dedup for this task. It
// is deliberately separate from OwnerID: ownership decides who may see or
// cancel the task, the dedup scope decides which ledger partition it writes to.
func (t *Task) DedupScope() uint { return t.UserID }
