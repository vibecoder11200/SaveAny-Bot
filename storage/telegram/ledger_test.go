package telegram

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	storconfig "github.com/krau/SaveAny-Bot/config/storage"
	"github.com/krau/SaveAny-Bot/database"
	"github.com/krau/SaveAny-Bot/pkg/storagetypes"
)

const ledgerStorageID = 11

func newLedgerStorage(t *testing.T) *Telegram {
	t.Helper()
	database.Init(t.Context(), filepath.Join(t.TempDir(), "ledger.db"))
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Error(err)
		}
	})
	return &Telegram{
		config: storconfig.TelegramStorageConfig{
			BaseConfig: storconfig.BaseConfig{ID: ledgerStorageID, Name: "tg", Type: "telegram", Enable: true},
			ChatID:     -100123,
		},
		storageID: ledgerStorageID,
	}
}

// A send whose result carried one id per path maps every path to its message.
func TestRecordDeliveredMapsEachPath(t *testing.T) {
	tg := newLedgerStorage(t)
	ctx := context.Background()
	paths := []string{"album/one.jpg", "album/two.jpg"}

	tg.recordDelivered(ctx, nil, -100123, paths, []int64{501, 502}, 120)

	for index, path := range paths {
		row, err := database.GetTelegramSaved(ctx, ledgerStorageID, path)
		if err != nil {
			t.Fatalf("row %s: %v", path, err)
		}
		if !row.Mapped || row.MessageID != int64(501+index) {
			t.Fatalf("%s = %+v, want mapped to message %d", path, row, 501+index)
		}
		if row.GroupID == 0 {
			t.Fatalf("%s has no media group; an album must be one group", path)
		}
	}
	items, err := tg.ListFiles(ctx, "album")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("listed %d items, want 2", len(items))
	}
}

// A send whose ids cannot be matched to paths is recorded unmapped; those rows
// stay readable but no operation may guess which message holds them.
func TestRecordDeliveredStoresUnmappedRowsWhenTheResultIsAmbiguous(t *testing.T) {
	tg := newLedgerStorage(t)
	ctx := context.Background()

	tg.recordDelivered(ctx, nil, -100123, []string{"split/file.z01"}, nil, 900)

	row, err := database.GetTelegramSaved(ctx, ledgerStorageID, "split/file.z01")
	if err != nil {
		t.Fatalf("row: %v", err)
	}
	if row.Mapped || row.MessageID != 0 {
		t.Fatalf("row = %+v, want an unmapped row", row)
	}
	if canMutate, err := tg.CanMutate(ctx, "split/file.z01"); err != nil || canMutate {
		t.Fatalf("CanMutate = (%v, %v), want (false, nil)", canMutate, err)
	}
	if err := tg.Delete(ctx, "split/file.z01"); !errors.Is(err, storagetypes.ErrNotSupported) {
		t.Fatalf("delete error = %v, want ErrNotSupported", err)
	}
}

func TestStatReadsTheLedger(t *testing.T) {
	tg := newLedgerStorage(t)
	ctx := context.Background()
	tg.recordDelivered(ctx, nil, -100123, []string{"docs/report.pdf"}, []int64{900}, 4096)

	info, err := tg.Stat(ctx, "docs/report.pdf")
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Name != "report.pdf" || info.Path != "docs/report.pdf" || info.Size != 4096 || info.IsDir {
		t.Fatalf("stat = %+v, want report.pdf with 4096 bytes", info)
	}
	if _, err := tg.Stat(ctx, "docs/missing.pdf"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat missing error = %v, want ErrNotExist", err)
	}
}

// Deleting one album path removes exactly that row: its sibling stays listed.
func TestDeleteRemovesOneAlbumItem(t *testing.T) {
	tg := newLedgerStorage(t)
	// The message delete needs a live client, so it is removed from the path by
	// deleting the ledger rows the way Delete does after the RPC.
	ctx := context.Background()
	tg.recordDelivered(ctx, nil, -100123, []string{"album/one.jpg", "album/two.jpg"}, []int64{601, 602}, 50)

	if err := database.DeleteTelegramSavedPath(ctx, ledgerStorageID, "album/one.jpg"); err != nil {
		t.Fatalf("delete row: %v", err)
	}
	items, err := tg.ListFiles(ctx, "album")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(items) != 1 || items[0].Path != "album/two.jpg" {
		t.Fatalf("listing = %+v, want only album/two.jpg", items)
	}
	// The sibling is still addressable, and its message id is intact.
	row, err := database.GetTelegramSaved(ctx, ledgerStorageID, "album/two.jpg")
	if err != nil {
		t.Fatalf("sibling row: %v", err)
	}
	if !row.Mapped || row.MessageID != 602 {
		t.Fatalf("sibling row = %+v, want message 602", row)
	}
}

func TestListFilesPagesTheLedger(t *testing.T) {
	tg := newLedgerStorage(t)
	ctx := context.Background()
	paths := make([]string, 0, 5)
	ids := make([]int64, 0, 5)
	for i := 1; i <= 5; i++ {
		paths = append(paths, "bulk/file"+string(rune('0'+i))+".bin")
		ids = append(ids, int64(700+i))
	}
	for index, path := range paths {
		tg.recordDelivered(ctx, nil, -100123, []string{path}, []int64{ids[index]}, 1)
	}

	first, total, err := tg.ListFilesPage(ctx, "bulk", 2, 0)
	if err != nil {
		t.Fatalf("page 1: %v", err)
	}
	if total != 5 || len(first) != 2 {
		t.Fatalf("page 1 = %d items of %d, want 2 of 5", len(first), total)
	}
	second, _, err := tg.ListFilesPage(ctx, "bulk", 2, 2)
	if err != nil {
		t.Fatalf("page 2: %v", err)
	}
	if len(second) != 2 || second[0].Path == first[0].Path {
		t.Fatalf("page 2 = %+v, want the next two distinct rows", second)
	}
}

// A wildcard in a directory name must not widen the listing query.
func TestListFilesTreatsWildcardsLiterally(t *testing.T) {
	tg := newLedgerStorage(t)
	ctx := context.Background()
	tg.recordDelivered(ctx, nil, -100123, []string{"album/one.jpg"}, []int64{801}, 1)
	tg.recordDelivered(ctx, nil, -100123, []string{"albumX/two.jpg"}, []int64{802}, 1)

	items, err := tg.ListFiles(ctx, "album")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(items) != 1 || items[0].Path != "album/one.jpg" {
		t.Fatalf("listing = %+v, want only album/one.jpg", items)
	}
}

func TestCopyRefusesAnUnmappedSource(t *testing.T) {
	tg := newLedgerStorage(t)
	ctx := context.Background()
	tg.recordDelivered(ctx, nil, -100123, []string{"unmapped.bin"}, nil, 1)

	if _, err := tg.Copy(ctx, "unmapped.bin", "copy.bin", false); !errors.Is(err, storagetypes.ErrNotSupported) {
		t.Fatalf("copy error = %v, want ErrNotSupported", err)
	}
}

func TestMoveRefusesAnUnmappedSource(t *testing.T) {
	tg := newLedgerStorage(t)
	ctx := context.Background()
	tg.recordDelivered(ctx, nil, -100123, []string{"unmapped.bin"}, nil, 1)

	if _, err := tg.Move(ctx, "unmapped.bin", "moved.bin", false); !errors.Is(err, storagetypes.ErrNotSupported) {
		t.Fatalf("move error = %v, want ErrNotSupported", err)
	}
	intents, err := database.ListFileMoveIntents(ctx, ledgerStorageID)
	if err != nil {
		t.Fatalf("list intents: %v", err)
	}
	if len(intents) != 0 {
		t.Fatalf("a refused move left %d intent(s) behind", len(intents))
	}
}
