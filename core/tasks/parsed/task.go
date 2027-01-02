package parsed

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"

	"github.com/krau/SaveAny-Bot/common/utils/netutil"
	"github.com/krau/SaveAny-Bot/config"
	"github.com/krau/SaveAny-Bot/core"
	"github.com/krau/SaveAny-Bot/pkg/enums/tasktype"
	"github.com/krau/SaveAny-Bot/pkg/parser"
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
	OwnerID    uint
	ID         string
	Ctx        context.Context
	Stor       storage.Storage
	StorPath   string
	item       *parser.Item
	httpClient *http.Client
	progress   ProgressTracker
	stream     bool

	totalResources  int64
	downloaded      atomic.Int64
	totalBytes      int64
	downloadedBytes atomic.Int64
	// skippedResources counts resources the content dedup dropped before any
	// upload.
	skippedResources atomic.Int64
	processing       map[string]ResourceInfo
	processingMu     sync.RWMutex
}

// SkippedFiles implements core.SkipReporter.
func (t *Task) SkippedFiles() (int, int) {
	return int(t.skippedResources.Load()), int(t.totalResources)
}

// Title implements core.Exectable.
func (t *Task) Title() string {
	return fmt.Sprintf("[%s](%s->%s:%s)", t.Type(), t.item.Title, t.Stor.Name(), t.StorPath)
}

func (t *Task) Type() tasktype.TaskType {
	return tasktype.TaskTypeParseditem
}

func (t *Task) TaskID() string {
	return t.ID
}

func NewTask(
	id string,
	ctx context.Context,
	stor storage.Storage,
	storPath string,
	item *parser.Item,
	progressTracker ProgressTracker,
	ownerID uint,
) *Task {
	client := netutil.DefaultParserHTTPClient()
	_, ok := stor.(storage.StorageCannotStream)
	stream := config.C().Stream && !ok
	return &Task{
		ID:             id,
		Ctx:            ctx,
		Stor:           stor,
		StorPath:       storPath,
		OwnerID:        ownerID,
		item:           item,
		totalResources: int64(len(item.Resources)),
		downloaded:     atomic.Int64{},
		totalBytes: func() int64 {
			var total int64
			for _, res := range item.Resources {
				if res.Size < 0 {
					continue // skip resources with unknown size
				}
				total += res.Size
			}
			return total
		}(),
		stream:          stream,
		downloadedBytes: atomic.Int64{},
		httpClient:      client,
		progress:        progressTracker,
		processing:      make(map[string]ResourceInfo),
		processingMu:    sync.RWMutex{},
	}
}

// OwnerUserID implements core.OwnerInfo.
func (t *Task) OwnerUserID() uint { return t.OwnerID }

// DedupScope reports the users.id that scopes content dedup for this task. It
// is deliberately separate from OwnerID: ownership decides who may see or
// cancel the task, the dedup scope decides which ledger partition it writes to.
func (t *Task) DedupScope() uint { return t.UserID }
