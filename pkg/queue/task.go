package queue

import (
	"container/list"
	"context"
	"sync"
	"time"
)

type Task[T any] struct {
	ID    string
	Title string
	// OwnerID is the users.id of the user who requested the task. 0 means the
	// task has no owner (created by the API or before ownership was recorded);
	// only the resolved owner may see those.
	OwnerID   uint
	Data      T
	ctx       context.Context
	cancel    context.CancelFunc
	created   time.Time
	element   *list.Element
	exclusive sync.Mutex
}

// Read-only info about a task
type TaskInfo struct {
	ID        string
	Created   time.Time
	Cancelled bool
	Title     string
	// OwnerID mirrors Task.OwnerID so listings can be scoped by requester.
	OwnerID uint
}

func NewTask[T any](ctx context.Context, id string, title string, data T) *Task[T] {
	cancelCtx, cancel := context.WithCancel(ctx)
	return &Task[T]{
		ID:      id,
		Title:   title,
		Data:    data,
		ctx:     cancelCtx,
		cancel:  cancel,
		created: time.Now(),
	}
}

func (t *Task[T]) Cancelled() bool {
	select {
	case <-t.ctx.Done():
		return true
	default:
		return false
	}
}

func (t *Task[T]) Cancel() {
	t.cancel()
}

func (t *Task[T]) Context() context.Context {
	return t.ctx
}

func (t *Task[T]) RunExclusive(fn func() error) error {
	t.exclusive.Lock()
	defer t.exclusive.Unlock()
	return fn()
}
