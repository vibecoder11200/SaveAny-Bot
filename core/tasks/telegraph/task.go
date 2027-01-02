package telegraph

import (
	"context"
	"fmt"
	"sync/atomic"

	"github.com/krau/SaveAny-Bot/core"
	"github.com/krau/SaveAny-Bot/pkg/enums/tasktype"
	"github.com/krau/SaveAny-Bot/pkg/telegraph"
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
	OwnerID  uint
	ID       string
	Ctx      context.Context
	PhPath   string
	Pics     []string
	Stor     storage.Storage
	StorPath string
	client   *telegraph.Client
	progress ProgressTracker

	cannotStream bool
	totalpics    int
	downloaded   atomic.Int64
	// skippedPics counts pictures the content dedup dropped before any upload.
	skippedPics atomic.Int64
}

// SkippedFiles implements core.SkipReporter.
func (t *Task) SkippedFiles() (int, int) {
	return int(t.skippedPics.Load()), t.totalpics
}

// Title implements core.Exectable.
func (t *Task) Title() string {
	return fmt.Sprintf("[%s](%s->%s:%s)", t.Type(), t.PhPath, t.Stor.Name(), t.StorPath)
}

func (t *Task) Type() tasktype.TaskType {
	return tasktype.TaskTypeTphpics
}

func NewTask(
	id string,
	ctx context.Context,
	phPath string,
	pics []string,
	stor storage.Storage,
	storPath string,
	client *telegraph.Client,
	progress ProgressTracker,
	ownerID uint,
) *Task {
	_, cannotStream := stor.(storage.StorageCannotStream)
	telegraph := &Task{
		ID:           id,
		Ctx:          ctx,
		PhPath:       phPath,
		Pics:         pics,
		Stor:         stor,
		StorPath:     storPath,
		OwnerID:      ownerID,
		client:       client,
		progress:     progress,
		cannotStream: cannotStream,
		totalpics:    len(pics),
		downloaded:   atomic.Int64{},
	}
	return telegraph
}

// OwnerUserID implements core.OwnerInfo.
func (t *Task) OwnerUserID() uint { return t.OwnerID }

// DedupScope reports the users.id that scopes content dedup for this task. It
// is deliberately separate from OwnerID: ownership decides who may see or
// cancel the task, the dedup scope decides which ledger partition it writes to.
func (t *Task) DedupScope() uint { return t.UserID }
