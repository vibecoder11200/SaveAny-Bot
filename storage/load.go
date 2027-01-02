package storage

import (
	"context"
	"fmt"
	"maps"
	"sync"
	"time"

	"github.com/charmbracelet/log"
	"github.com/krau/SaveAny-Bot/config"
	storenum "github.com/krau/SaveAny-Bot/pkg/enums/storage"
	"golang.org/x/sync/singleflight"
)

var (
	storageMu sync.RWMutex
	// Storages maps storage names to initialized storage instances.
	Storages = make(map[string]Storage)

	errorsMu   sync.RWMutex
	lastErrors = make(map[string]string)

	retiredMu sync.Mutex
	retired   []retiredGeneration

	initFlight singleflight.Group
)

// retiredGrace is how long a retired storage generation stays open after a
// reload. Tasks that started before the reload still hold the instances they
// resolved, so closing immediately would break them mid-upload; keeping the
// generation forever leaks goroutines and connection pools. The grace period
// is the trade-off, and CloseAll closes whatever is still retired.
var retiredGrace = time.Hour

// retiredGeneration is one storage map that a reload replaced. It is closed
// once its grace period ends.
type retiredGeneration struct {
	storages map[string]Storage
	closeAt  time.Time
}

// retireGeneration records the storage map a reload just replaced.
func retireGeneration(storages map[string]Storage, now time.Time) {
	if len(storages) == 0 {
		return
	}
	retiredMu.Lock()
	retired = append(retired, retiredGeneration{storages: storages, closeAt: now.Add(retiredGrace)})
	retiredMu.Unlock()
}

// sweepRetired closes every retired generation whose grace period ended at
// now, so repeated reloads do not accumulate open backends.
func sweepRetired(now time.Time) {
	retiredMu.Lock()
	var closing []Storage
	keep := make([]retiredGeneration, 0, len(retired))
	for _, generation := range retired {
		if now.Before(generation.closeAt) {
			keep = append(keep, generation)
			continue
		}
		for _, st := range generation.storages {
			closing = append(closing, st)
		}
	}
	retired = keep
	retiredMu.Unlock()
	for _, st := range closing {
		closeStorage(st)
	}
}

// closeStorage closes one storage instance, if it can be closed.
func closeStorage(st Storage) {
	if closer, ok := st.(StorageCloser); ok {
		closer.Close()
	}
}

// GetStorage returns the initialized storage instance for name, without
// creating one on demand.
func GetStorage(name string) (Storage, bool) {
	storageMu.RLock()
	defer storageMu.RUnlock()
	s, ok := Storages[name]
	return s, ok
}

// AllStorages returns a snapshot copy of all initialized storages.
func AllStorages() map[string]Storage {
	storageMu.RLock()
	defer storageMu.RUnlock()
	out := make(map[string]Storage, len(Storages))
	maps.Copy(out, Storages)
	return out
}

// LastErrors returns the initialization errors from the last Reload.
func LastErrors() map[string]string {
	errorsMu.RLock()
	defer errorsMu.RUnlock()
	out := make(map[string]string, len(lastErrors))
	maps.Copy(out, lastErrors)
	return out
}

// ID returns the stable database ID for an initialized storage, or zero when
// the storage cannot be resolved from the current config.
func ID(st Storage) uint {
	if st == nil {
		return 0
	}
	if cfg := config.C().GetStorageByName(st.Name()); cfg != nil {
		return cfg.GetID()
	}
	return 0
}

// GetStorageByName returns storage by name from cache or creates a new one.
func GetStorageByName(ctx context.Context, name string) (Storage, error) {
	if name == "" {
		return nil, ErrStorageNameEmpty
	}

	storageMu.RLock()
	storage, ok := Storages[name]
	storageMu.RUnlock()
	if ok {
		return storage, nil
	}
	cfg := config.C().GetStorageByName(name)
	if cfg == nil {
		return nil, fmt.Errorf("storage %s not found", name)
	}

	v, err, _ := initFlight.Do("storage:"+name, func() (any, error) {
		storageMu.RLock()
		if existing, ok := Storages[name]; ok {
			storageMu.RUnlock()
			return existing, nil
		}
		storageMu.RUnlock()
		storage, err := NewStorage(ctx, cfg)
		if err != nil {
			return nil, err
		}
		storageMu.Lock()
		defer storageMu.Unlock()
		if existing, ok := Storages[name]; ok {
			return existing, nil
		}
		Storages[name] = storage
		return storage, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(Storage), nil
}

func GetStorageByID(ctx context.Context, id uint) (Storage, error) {
	cfg := config.C().GetStorageByID(id)
	if cfg == nil {
		return nil, fmt.Errorf("storage ID %d not found", id)
	}
	return GetStorageByName(ctx, cfg.GetName())
}

func GetStorageByUserIDAndID(ctx context.Context, chatID int64, id uint) (Storage, error) {
	if id == 0 {
		return nil, ErrStorageNameEmpty
	}
	if !config.C().HasStorageID(chatID, id) {
		return nil, fmt.Errorf("no storage ID %d for user %d", id, chatID)
	}
	return GetStorageByID(ctx, id)
}

func GetStorageByUserIDAndName(ctx context.Context, chatID int64, name string) (Storage, error) {
	if name == "" {
		return nil, ErrStorageNameEmpty
	}
	if !config.C().HasStorage(chatID, name) {
		return nil, fmt.Errorf("no storage %s for user %d", name, chatID)
	}
	return GetStorageByName(ctx, name)
}

func GetUserStorages(ctx context.Context, chatID int64) []Storage {
	if chatID <= 0 {
		return nil
	}
	var storages []Storage
	for _, id := range config.C().GetStorageIDsByUserID(chatID) {
		storage, err := GetStorageByID(ctx, id)
		if err != nil {
			continue
		}
		storages = append(storages, storage)
	}
	return storages
}

// Reload rebuilds the storage registry from the current config snapshot.
func Reload(ctx context.Context) []error {
	logger := log.FromContext(ctx)
	logger.Debug("reloading storages...")

	initCtx := context.WithoutCancel(ctx)
	newStorages := make(map[string]Storage)
	errs := make(map[string]string)
	var out []error
	for _, storageCfg := range config.C().Storages {
		name := storageCfg.GetName()
		st, err := NewStorage(initCtx, storageCfg)
		if err != nil {
			errs[name] = err.Error()
			out = append(out, fmt.Errorf("storage %s: %w", name, err))
			logger.Errorf("failed to load storage %s: %v", name, err)
			continue
		}
		newStorages[name] = st
	}

	if err := ctx.Err(); err != nil {
		for _, st := range newStorages {
			closeStorage(st)
		}
		return append(out, err)
	}

	storageMu.Lock()
	old := Storages
	Storages = newStorages
	storageMu.Unlock()

	// Retired instances stay open for a grace period: in-flight tasks may
	// still hold them. sweepRetired releases the generations whose window has
	// already passed, which also covers the previous reload's leftovers.
	now := time.Now()
	retireGeneration(old, now)
	sweepRetired(now)

	errorsMu.Lock()
	lastErrors = errs
	errorsMu.Unlock()

	logger.Infof("successfully loaded %d storages", len(newStorages))
	resumeInterruptedMoves(initCtx, logger, newStorages)
	return out
}

// moveResumeTimeout bounds one storage's recovery pass so a slow remote cannot
// hold the boot path open.
const moveResumeTimeout = 2 * time.Minute

// resumeInterruptedMoves finishes moves a crash left half-done. It runs off the
// boot path: the storage is already usable, and a failed recovery is reported
// rather than fatal.
func resumeInterruptedMoves(ctx context.Context, logger *log.Logger, storages map[string]Storage) {
	for name, st := range storages {
		resumer, ok := st.(StorageMoveResumer)
		if !ok {
			continue
		}
		go func(name string, resumer StorageMoveResumer) {
			resumeCtx, cancel := context.WithTimeout(ctx, moveResumeTimeout)
			defer cancel()
			if err := resumer.ResumeMoves(resumeCtx); err != nil {
				logger.Warnf("Failed to resume interrupted moves for storage %s: %v", name, err)
			}
		}(name, resumer)
	}
}

// CloseAll closes every initialized storage.
func CloseAll() {
	storageMu.Lock()
	all := make([]Storage, 0, len(Storages))
	for _, st := range Storages {
		all = append(all, st)
	}
	Storages = make(map[string]Storage)
	storageMu.Unlock()
	retiredMu.Lock()
	for _, generation := range retired {
		for _, st := range generation.storages {
			all = append(all, st)
		}
	}
	retired = nil
	retiredMu.Unlock()
	for _, st := range all {
		closeStorage(st)
	}
}

// GetTelegramStorageByUserID returns the first enabled Telegram storage for the user.
func GetTelegramStorageByUserID(ctx context.Context, chatID int64) (Storage, error) {
	storages := GetUserStorages(ctx, chatID)
	for _, stor := range storages {
		if stor.Type() == storenum.Telegram {
			return stor, nil
		}
	}
	return nil, fmt.Errorf("no telegram storage found for user %d", chatID)
}
