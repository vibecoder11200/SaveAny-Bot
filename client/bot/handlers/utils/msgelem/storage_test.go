package msgelem

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/gotd/td/tg"
	"github.com/krau/SaveAny-Bot/common/cache"
	"github.com/krau/SaveAny-Bot/config"
	storcfg "github.com/krau/SaveAny-Bot/config/storage"
	storenum "github.com/krau/SaveAny-Bot/pkg/enums/storage"
	"github.com/krau/SaveAny-Bot/pkg/tcbdata"
	"github.com/krau/SaveAny-Bot/pkg/tfile"
	"github.com/krau/SaveAny-Bot/storage"
)

type keyboardStubStorage struct {
	name string
}

func (s *keyboardStubStorage) Init(context.Context, storcfg.StorageConfig) error { return nil }
func (s *keyboardStubStorage) Type() storenum.StorageType                        { return storenum.Local }
func (s *keyboardStubStorage) Name() string                                      { return s.name }
func (s *keyboardStubStorage) Save(context.Context, io.Reader, string) error     { return nil }
func (s *keyboardStubStorage) Exists(context.Context, string) (bool, error)      { return false, nil }

// TestBuildAddSelectStorageKeyboardPreservesMergeBatch exercises the hop the
// red-team review flagged: the keyboard rebuilds tcbdata.Add field by field,
// and dropping MergeBatch silently downgraded a merged batch to a plain album
// once the user picked a storage. The assertion reads the value back from the
// cache the callback will decode, not the function's input.
func TestBuildAddSelectStorageKeyboardPreservesMergeBatch(t *testing.T) {
	oldCfg := config.C()
	cfg := oldCfg
	cfg.Cache.NumCounters = 1e5
	cfg.Cache.MaxCost = 1e6
	cfg.Cache.TTL = 60
	config.Set(cfg)
	t.Cleanup(func() { config.Set(oldCfg) })
	cache.Init()

	markup, err := BuildAddSelectStorageKeyboard(
		[]storage.Storage{&keyboardStubStorage{name: "local"}},
		tcbdata.Add{
			Files:      []tfile.TGFileMessage{nil, nil},
			AsBatch:    true,
			MergeBatch: true,
		},
	)
	if err != nil {
		t.Fatalf("BuildAddSelectStorageKeyboard: %v", err)
	}
	if len(markup.Rows) != 1 || len(markup.Rows[0].Buttons) != 1 {
		t.Fatalf("keyboard buttons = %+v, want one storage button", markup.Rows)
	}
	callback, ok := markup.Rows[0].Buttons[0].Type.(*tg.InlineButtonTypeCallback)
	if !ok {
		t.Fatalf("button type = %T, want *tg.InlineButtonTypeCallback", markup.Rows[0].Buttons[0].Type)
	}
	dataID := strings.TrimPrefix(string(callback.Data), tcbdata.TypeAdd+" ")
	if dataID == string(callback.Data) {
		t.Fatalf("callback data = %q, want the add prefix", callback.Data)
	}
	got, ok := cache.Get[tcbdata.Add](dataID)
	if !ok {
		t.Fatalf("cached add data %q missing", dataID)
	}
	if !got.MergeBatch {
		t.Fatal("MergeBatch dropped by BuildAddSelectStorageKeyboard")
	}
	if !got.AsBatch || len(got.Files) != 2 {
		t.Fatalf("cached add data = %+v, want AsBatch with 2 files", got)
	}
}
