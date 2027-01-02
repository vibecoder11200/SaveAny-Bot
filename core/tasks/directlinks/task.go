package directlinks

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"

	"github.com/krau/SaveAny-Bot/config"
	"github.com/krau/SaveAny-Bot/core"
	"github.com/krau/SaveAny-Bot/pkg/enums/tasktype"
	"github.com/krau/SaveAny-Bot/storage"
)

type File struct {
	Name string
	URL  string
	Size int64
	// uploadHash caches the sha256 computed by the pre-upload dedup check so
	// the post-upload record never re-hashes.
	uploadHash string
}

func (f *File) FileName() string {
	return f.Name
}

func (f *File) FileSize() int64 {
	return f.Size
}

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
	ctx      context.Context
	files    []*File
	Storage  storage.Storage
	StorPath string
	Progress ProgressTracker

	client          *http.Client
	stream          bool
	totalBytes      int64
	downloadedBytes atomic.Int64
	totalFiles      int64
	downloaded      atomic.Int64
	// skippedFiles counts links the content dedup dropped before any upload.
	skippedFiles atomic.Int64
	processing   map[string]*File
	processingMu sync.RWMutex
}

// SkippedFiles implements core.SkipReporter.
func (t *Task) SkippedFiles() (int, int) {
	return int(t.skippedFiles.Load()), int(t.totalFiles)
}

// Title implements core.Exectable.
func (t *Task) Title() string {
	return fmt.Sprintf("[%s](%s...->%s:%s)", t.Type(), t.files[0].Name, t.Storage.Name(), t.StorPath)
}

// DownloadedBytes implements TaskInfo.
func (t *Task) DownloadedBytes() int64 {
	return t.downloadedBytes.Load()
}

// Processing implements TaskInfo.
func (t *Task) Processing() []FileInfo {
	t.processingMu.RLock()
	defer t.processingMu.RUnlock()
	infos := make([]FileInfo, 0, len(t.processing))
	for _, f := range t.processing {
		infos = append(infos, f)
	}
	return infos
}

// StorageName implements TaskInfo.
func (t *Task) StorageName() string {
	return t.Storage.Name()
}

// StoragePath implements TaskInfo.
func (t *Task) StoragePath() string {
	if len(t.files) == 1 {
		return t.StorPath + "/" + t.files[0].Name
	}
	return t.StorPath
}

// TotalBytes implements TaskInfo.
func (t *Task) TotalBytes() int64 {
	return t.totalBytes
}

// TotalFiles implements TaskInfo.
func (t *Task) TotalFiles() int {
	return int(t.totalFiles)
}

func (t *Task) Type() tasktype.TaskType {
	return tasktype.TaskTypeDirectlinks
}

func (t *Task) TaskID() string {
	return t.ID
}

func NewTask(
	id string,
	ctx context.Context,
	links []string,
	stor storage.Storage,
	storPath string,
	progressTracker ProgressTracker,
	ownerID uint,
) *Task {
	_, ok := stor.(storage.StorageCannotStream)
	stream := config.C().Stream && !ok
	files := make([]*File, 0, len(links))
	seen := make(map[string]struct{}, len(links))
	for _, link := range links {
		if _, duplicate := seen[link]; duplicate {
			continue
		}
		seen[link] = struct{}{}
		files = append(files, &File{
			URL: link,
		})
	}
	return &Task{
		ID:           id,
		ctx:          ctx,
		files:        files,
		Storage:      stor,
		StorPath:     storPath,
		Progress:     progressTracker,
		OwnerID:      ownerID,
		stream:       stream,
		client:       http.DefaultClient,
		processing:   make(map[string]*File),
		processingMu: sync.RWMutex{},
		totalFiles:   int64(len(files)),
	}
}

// OwnerUserID implements core.OwnerInfo.
func (t *Task) OwnerUserID() uint { return t.OwnerID }

// DedupScope reports the users.id that scopes content dedup for this task. It
// is deliberately separate from OwnerID: ownership decides who may see or
// cancel the task, the dedup scope decides which ledger partition it writes to.
func (t *Task) DedupScope() uint { return t.UserID }
