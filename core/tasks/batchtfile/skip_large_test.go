package batchtfile

import (
	"context"
	"io"
	"testing"

	"github.com/gotd/td/telegram/downloader"
	"github.com/gotd/td/tg"
	storcfg "github.com/krau/SaveAny-Bot/config/storage"
	"github.com/krau/SaveAny-Bot/core"
	storenum "github.com/krau/SaveAny-Bot/pkg/enums/storage"
	"github.com/krau/SaveAny-Bot/storage"
)

type skipLargeFile struct {
	name string
	size int64
}

func (f *skipLargeFile) Location() tg.InputFileLocationClass { return nil }
func (f *skipLargeFile) Dler() downloader.Client             { return nil }
func (f *skipLargeFile) Size() int64                         { return f.size }
func (f *skipLargeFile) Name() string                        { return f.name }
func (f *skipLargeFile) SetName(name string)                 { f.name = name }
func (f *skipLargeFile) FileUniqueID() string                { return "" }

type skipLargeStorage struct {
	limit int64
}

func (s *skipLargeStorage) Init(context.Context, storcfg.StorageConfig) error { return nil }
func (s *skipLargeStorage) Type() storenum.StorageType                        { return storenum.Local }
func (s *skipLargeStorage) Name() string                                      { return "local" }
func (s *skipLargeStorage) Save(context.Context, io.Reader, string) error     { return nil }
func (s *skipLargeStorage) Exists(context.Context, string) (bool, error)      { return false, nil }
func (s *skipLargeStorage) SkipLargeLimit(context.Context) (int64, bool)      { return s.limit, true }

var _ storage.Storage = (*skipLargeStorage)(nil)

// TestSkipLargeElementMarksItemSkipped proves a merged-batch element the
// storage refuses by size policy is reported as skipped, not failed, and
// never enters the retry/upload path.
func TestSkipLargeElementMarksItemSkipped(t *testing.T) {
	stor := &skipLargeStorage{limit: 10}
	elems := []TaskElement{{
		ID:      "elem-1",
		Storage: stor,
		Path:    "inbox/big/big.bin",
		File:    &skipLargeFile{name: "big.bin", size: 100},
	}}
	task := NewBatchTGFileTask("task-1", context.Background(), elems, nil, true, 0, 0)
	if err := task.processElement(t.Context(), &task.elems[0]); err != nil {
		t.Fatalf("processElement = %v, want nil for a policy skip", err)
	}
	if !task.itemIsSkipped("elem-1") {
		t.Fatal("oversize batch element not marked skipped")
	}
	results := task.ItemResults()
	if len(results) != 1 || results[0].Status != core.ItemStatusSkipped {
		t.Fatalf("item results = %+v, want one skipped item", results)
	}
}
