package rclone

import (
	"errors"
	"testing"
)

func TestPublishFirstFreeSkipsTakenNames(t *testing.T) {
	taken := map[string]bool{"album/photo.jpg": true, "album/photo_1.jpg": true}
	var published []string
	stored, err := publishFirstFree("album/photo.jpg",
		func(candidate string) (bool, error) { return taken[candidate], nil },
		func(candidate string) error {
			published = append(published, candidate)
			return nil
		})
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	if stored != "album/photo_2.jpg" {
		t.Fatalf("published path = %q, want album/photo_2.jpg", stored)
	}
	if len(published) != 1 || published[0] != stored {
		t.Fatalf("published = %v, want exactly [%s]", published, stored)
	}
}

func TestPublishFirstFreeStopsOnMoveFailure(t *testing.T) {
	moveErr := errors.New("remote rejected the move")
	stored, err := publishFirstFree("album/photo.jpg",
		func(string) (bool, error) { return false, nil },
		func(string) error { return moveErr })
	if !errors.Is(err, moveErr) {
		t.Fatalf("error = %v, want the move failure", err)
	}
	if stored != "" {
		t.Fatalf("stored = %q, want empty on failure", stored)
	}
}

func TestPublishFirstFreeGivesUpAfterTheAttemptLimit(t *testing.T) {
	stored, err := publishFirstFree("photo.jpg",
		func(string) (bool, error) { return true, nil },
		func(string) error {
			t.Fatal("must not publish onto a taken name")
			return nil
		})
	if !errors.Is(err, ErrFailedToSaveFile) {
		t.Fatalf("error = %v, want ErrFailedToSaveFile", err)
	}
	if stored != "" {
		t.Fatalf("stored = %q, want empty", stored)
	}
}
