package telegram

import (
	"context"
	"errors"
	"testing"

	storconfig "github.com/krau/SaveAny-Bot/config/storage"
	"github.com/krau/SaveAny-Bot/pkg/storagetypes"
)

func TestClaimCandidateKeepsTheChatPrefix(t *testing.T) {
	cases := []struct {
		requested string
		attempt   int
		want      string
	}{
		{"-1001234567890/photo.jpg", 1, "-1001234567890/photo_1.jpg"},
		{"photo.jpg", 2, "photo_2.jpg"},
		{"album/archive.tar.gz", 1, "album/archive.tar_1.gz"},
		{"noext", 3, "noext_3"},
	}
	for _, tc := range cases {
		if got := claimCandidate(tc.requested, tc.attempt); got != tc.want {
			t.Errorf("claimCandidate(%q, %d) = %q, want %q", tc.requested, tc.attempt, got, tc.want)
		}
	}
}

// A storage that never bound a database id must say so instead of claiming
// paths under storage 0 or silently reporting "not saved".
func TestUnboundStorageRefusesLedgerWork(t *testing.T) {
	tg := &Telegram{config: storconfig.TelegramStorageConfig{
		BaseConfig: storconfig.BaseConfig{Name: "unbound-telegram"},
	}}
	ctx := context.Background()

	if _, err := tg.claimPath(ctx, "album/photo.jpg"); !errors.Is(err, storagetypes.ErrStorageIDUnbound) {
		t.Fatalf("claimPath error = %v, want ErrStorageIDUnbound", err)
	}
	if _, err := tg.Exists(ctx, "album/photo.jpg"); !errors.Is(err, storagetypes.ErrStorageIDUnbound) {
		t.Fatalf("Exists error = %v, want ErrStorageIDUnbound", err)
	}
	if err := tg.recordSaved(ctx, "album/photo.jpg"); !errors.Is(err, storagetypes.ErrStorageIDUnbound) {
		t.Fatalf("recordSaved error = %v, want ErrStorageIDUnbound", err)
	}
}

func TestBoundStorageIDWinsOverNameLookup(t *testing.T) {
	tg := &Telegram{
		config:    storconfig.TelegramStorageConfig{BaseConfig: storconfig.BaseConfig{Name: "renamed-storage"}},
		storageID: 42,
	}
	if got := tg.dbID(); got != 42 {
		t.Fatalf("dbID = %d, want the id bound at Init (42)", got)
	}
}
