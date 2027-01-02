// Package taskstatus defines the persisted and public task status vocabulary.
package taskstatus

// Status is the lifecycle state of a task.
type Status string

const (
	Queued    Status = "queued"
	Running   Status = "running"
	Completed Status = "completed"
	Partial   Status = "partial"
	// Skipped marks a task that saved nothing because dedup or a storage size
	// policy dropped every file it handled — a finished run, not a failure.
	Skipped   Status = "skipped"
	Failed    Status = "failed"
	Cancelled Status = "cancelled"
)

func (s Status) String() string { return string(s) }

// IsTerminal reports whether the status is a final state.
func (s Status) IsTerminal() bool {
	switch s {
	case Completed, Partial, Skipped, Failed, Cancelled:
		return true
	default:
		return false
	}
}

func Values() []Status {
	return []Status{Queued, Running, Completed, Partial, Skipped, Failed, Cancelled}
}
