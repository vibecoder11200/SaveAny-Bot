package batchtfile

import (
	"strings"
	"testing"

	"github.com/krau/SaveAny-Bot/common/i18n"
)

type doneTestInfo struct {
	items []TaskItemProgress
	size  int64
}

func (doneTestInfo) TaskID() string                { return "task" }
func (i doneTestInfo) TotalSize() int64            { return i.size }
func (i doneTestInfo) Downloaded() int64           { return i.size }
func (i doneTestInfo) ActualTotalSize() int64      { return i.size }
func (i doneTestInfo) Count() int                  { return len(i.items) }
func (doneTestInfo) Processing() []TaskElementInfo { return nil }
func (i doneTestInfo) Items() []TaskItemProgress   { return i.items }

// A skip decided while the batch runs (dedup hit, storage size policy) leaves
// the item in ItemPhaseSkipped. The final summary must count it as skipped
// instead of announcing a clean completion with every file reported as saved.
func TestBatchDoneCountsExecutionSkips(t *testing.T) {
	i18n.Init("en")
	tests := []struct {
		name        string
		items       []TaskItemProgress
		skipped     []string
		wantSkipped string
	}{
		{
			name:        "all saved",
			items:       []TaskItemProgress{{Phase: ItemPhaseCompleted}, {Phase: ItemPhaseCompleted}},
			wantSkipped: "",
		},
		{
			name:        "one execution skip",
			items:       []TaskItemProgress{{Phase: ItemPhaseCompleted}, {Phase: ItemPhaseSkipped}},
			wantSkipped: "Skipped: <code>1</code>",
		},
		{
			name:        "execution and creation skips add up",
			items:       []TaskItemProgress{{Phase: ItemPhaseCompleted}, {Phase: ItemPhaseSkipped}},
			skipped:     []string{"conflict.bin"},
			wantSkipped: "Skipped: <code>2</code>",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			markup := buildBatchDoneMarkup(t.Context(), doneTestInfo{items: tt.items, size: 2048}, tt.skipped, nil)
			if tt.wantSkipped == "" {
				if !strings.Contains(markup, "✅ Completed") {
					t.Fatalf("clean run lost the completed wording: %q", markup)
				}
				if strings.Contains(markup, "Skipped") {
					t.Fatalf("clean run reports skipped files: %q", markup)
				}
				return
			}
			if strings.Contains(markup, "✅ Completed") {
				t.Fatalf("skip reported as a clean completion: %q", markup)
			}
			if !strings.Contains(markup, tt.wantSkipped) {
				t.Fatalf("markup %q does not contain %q", markup, tt.wantSkipped)
			}
			if !strings.Contains(markup, "Succeeded: <code>1</code>") {
				t.Fatalf("markup %q miscounts the saved files", markup)
			}
		})
	}
}
