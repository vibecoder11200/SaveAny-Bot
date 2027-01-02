package storage

import (
	"context"
	"errors"
	"io"
	"testing"

	storcfg "github.com/krau/SaveAny-Bot/config/storage"
	storenum "github.com/krau/SaveAny-Bot/pkg/enums/storage"
	"github.com/krau/SaveAny-Bot/pkg/storagetypes"
)

// stubStorage implements only the base contract, so every capability must be
// reported as absent and every helper must answer ErrNotSupported.
type stubStorage struct{}

func (stubStorage) Init(context.Context, storcfg.StorageConfig) error { return nil }
func (stubStorage) Type() storenum.StorageType                        { return storenum.Local }
func (stubStorage) Name() string                                      { return "stub" }
func (stubStorage) Save(context.Context, io.Reader, string) error     { return nil }
func (stubStorage) Exists(context.Context, string) (bool, error)      { return false, nil }

func TestCapabilitiesAreDerivedFromTheInstance(t *testing.T) {
	caps := CapabilitiesOf(stubStorage{})
	if caps.Stat || caps.Delete || caps.Copy || caps.Move || caps.List || caps.Read || caps.RecursiveDelete {
		t.Fatalf("capabilities = %+v, want none for a bare implementation", caps)
	}
}

func TestHelpersReportNotSupported(t *testing.T) {
	ctx := context.Background()
	if _, err := Stat(ctx, stubStorage{}, "x"); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("Stat error = %v, want ErrNotSupported", err)
	}
	if err := Delete(ctx, stubStorage{}, "x"); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("Delete error = %v, want ErrNotSupported", err)
	}
	if _, err := Copy(ctx, stubStorage{}, "a", "b", false); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("Copy error = %v, want ErrNotSupported", err)
	}
	if _, err := Move(ctx, stubStorage{}, "a", "b", false); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("Move error = %v, want ErrNotSupported", err)
	}
}

// implementedStorage adds the file-operation set, so the capability set and the
// helpers both see it without any registration list.
type implementedStorage struct{ stubStorage }

func (implementedStorage) Stat(context.Context, string) (storagetypes.FileInfo, error) {
	return storagetypes.FileInfo{Path: "x"}, nil
}
func (implementedStorage) Delete(context.Context, string) error { return nil }
func (implementedStorage) Copy(context.Context, string, string, bool) (string, error) {
	return "b", nil
}
func (implementedStorage) Move(context.Context, string, string, bool) (string, error) {
	return "b", nil
}

func TestCapabilitiesFollowTheImplementedInterfaces(t *testing.T) {
	instance := implementedStorage{}
	caps := CapabilitiesOf(instance)
	if !caps.Stat || !caps.Delete || !caps.Copy || !caps.Move {
		t.Fatalf("capabilities = %+v, want the implemented operations", caps)
	}
	if caps.RecursiveDelete || caps.List || caps.Read {
		t.Fatalf("capabilities = %+v, want the missing operations absent", caps)
	}
	if _, err := Stat(context.Background(), instance, "x"); err != nil {
		t.Fatalf("Stat: %v", err)
	}
}

// The sentinels are shared with the backends, so an error wrapped by a backend
// must match the storage-level name.
func TestSentinelsMatchTheBackendContract(t *testing.T) {
	if !errors.Is(storagetypes.ErrNotSupported, ErrNotSupported) {
		t.Fatal("ErrNotSupported does not match the backend sentinel")
	}
	if !errors.Is(storagetypes.ErrAlreadyExists, ErrTargetExists) {
		t.Fatal("ErrTargetExists does not match ErrAlreadyExists")
	}
	if !errors.Is(storagetypes.ErrDirectory, ErrDirectory) {
		t.Fatal("ErrDirectory does not match the backend sentinel")
	}
}
