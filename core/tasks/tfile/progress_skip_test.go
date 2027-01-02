package tfile

import (
	"errors"
	"strings"
	"testing"

	"github.com/krau/SaveAny-Bot/common/i18n"
)

type skipInfo struct {
	kind skipKind
}

func (skipInfo) TaskID() string       { return "task" }
func (skipInfo) FileName() string     { return "clip.mp4" }
func (skipInfo) FileSize() int64      { return 1 << 20 }
func (skipInfo) StoragePath() string  { return "inbox/clip.mp4" }
func (skipInfo) StorageName() string  { return "tg" }
func (i skipInfo) skipKind() skipKind { return i.kind }

// A file the dedup layer or the storage size policy dropped was never saved:
// its final message must say so instead of reporting a completed save.
func TestSingleDoneReportsSkip(t *testing.T) {
	i18n.Init("en")
	tests := []struct {
		name string
		kind skipKind
		want string
	}{
		{name: "saved", kind: skipNone, want: "✅ Completed"},
		{name: "duplicate", kind: skipDuplicate, want: "⏭️ Duplicate skipped"},
		{name: "too large", kind: skipTooLarge, want: "⏭️ Skipped, file too large"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			message := buildSingleDoneMessage(t.Context(), skipInfo{kind: tt.kind}, 0, nil)
			if message.Err != nil {
				t.Fatalf("render error: %v", message.Err)
			}
			if !strings.Contains(message.Text, tt.want) {
				t.Fatalf("message %q does not contain %q", message.Text, tt.want)
			}
			if !strings.Contains(message.Text, "clip.mp4") {
				t.Fatalf("message %q lost the file name", message.Text)
			}
		})
	}
}

// A failure is still a failure: the skip wording never outranks the error.
func TestSingleDoneSkipDoesNotHideFailure(t *testing.T) {
	i18n.Init("en")
	message := buildSingleDoneMessage(t.Context(), skipInfo{kind: skipDuplicate}, 0, errors.New("upload rejected"))
	if !strings.Contains(message.Text, "❌ Processing failed") {
		t.Fatalf("message %q does not report the failure", message.Text)
	}
}

func TestTaskSkipKind(t *testing.T) {
	tests := []struct {
		name         string
		skippedDedup bool
		skippedLarge bool
		want         skipKind
	}{
		{name: "saved", want: skipNone},
		{name: "dedup", skippedDedup: true, want: skipDuplicate},
		{name: "size policy", skippedLarge: true, want: skipTooLarge},
		{name: "both flags", skippedDedup: true, skippedLarge: true, want: skipDuplicate},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			task := &Task{skippedDedup: tt.skippedDedup, skippedLarge: tt.skippedLarge}
			if got := task.skipKind(); got != tt.want {
				t.Fatalf("skipKind() = %v, want %v", got, tt.want)
			}
		})
	}
}
