package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"

	"github.com/charmbracelet/log"
	"github.com/krau/SaveAny-Bot/client/bot"
	"github.com/krau/SaveAny-Bot/client/user"
	"github.com/krau/SaveAny-Bot/common/tdler"
	"github.com/krau/SaveAny-Bot/common/upload"
	"github.com/krau/SaveAny-Bot/core"
	"github.com/krau/SaveAny-Bot/database"
	"github.com/krau/SaveAny-Bot/pkg/enums/taskstatus"
	"github.com/krau/SaveAny-Bot/pkg/taskspec"
	"github.com/krau/mygotg/ext"
)

type cachePathReporter interface {
	CachePaths() []string
}

var activeTelegramClients = func() []*ext.Context {
	return []*ext.Context{bot.ExtContext(), user.GetCtx()}
}

func cleanupTGFilesArtifacts(ctx context.Context, record *database.TaskRecord, task core.Executable) {
	paths := tgfileCachePaths(ctx, record, task)
	if len(paths) == 0 {
		return
	}
	clients := activeTelegramClients()
	for _, cachePath := range paths {
		tdler.CleanupCache(ctx, cachePath, clients...)
	}
}

func tgfileCachePaths(ctx context.Context, record *database.TaskRecord, task core.Executable) []string {
	if source, ok := task.(cachePathReporter); ok {
		if paths := source.CachePaths(); len(paths) > 0 {
			return paths
		}
	}
	if record == nil || record.Params == "" {
		return nil
	}
	var spec taskspec.TGFile
	if err := json.Unmarshal([]byte(record.Params), &spec); err != nil {
		log.FromContext(ctx).Warnf("Failed to decode tgfiles parameters for task %s: %v", record.TaskID, err)
		return nil
	}
	paths := make([]string, 0, len(spec.Items))
	for _, item := range spec.Items {
		itemID := item.ID
		if itemID == "" && len(spec.Items) == 1 {
			itemID = record.TaskID
		}
		if itemID == "" {
			continue
		}
		cachePath, err := tdler.CachePath(itemID, item.Name)
		if err != nil {
			log.FromContext(ctx).Warnf("Failed to resolve cache path for task %s: %v", record.TaskID, err)
			continue
		}
		paths = append(paths, cachePath)
	}
	return paths
}

// stagingOrphanAge is how old a staging directory must be before the sweeper
// considers it abandoned. Active uploads keep their directory fresh, so this
// only reclaims crash orphans (staged payload with no useable record).
const stagingOrphanAge = time.Hour

// cleanupStaging removes web-upload staging directories that cannot belong to
// a live task: no record (a crash between receive and record creation), or a
// record already terminal (a crash before the task-owned cleanup ran). Queued
// and running uploads keep their payload for resume.
func cleanupStaging(ctx context.Context) {
	root, err := upload.StagingRoot()
	if err != nil {
		return
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.FromContext(ctx).Warnf("Failed to scan upload staging: %v", err)
		}
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil || time.Since(info.ModTime()) < stagingOrphanAge {
			continue
		}
		record, err := database.GetTaskRecord(ctx, entry.Name())
		if err != nil && !database.IsNotFound(err) {
			// Unknown record state: do not delete.
			continue
		}
		if err == nil && record != nil &&
			(record.Status == taskstatus.Queued.String() || record.Status == taskstatus.Running.String()) {
			// A live upload keeps its payload for resume.
			continue
		}
		if err := upload.RemoveStaging(root, entry.Name()); err != nil {
			log.FromContext(ctx).Warnf("Failed to remove orphaned upload staging %s: %v", entry.Name(), err)
			continue
		}
		log.FromContext(ctx).Infof("Removed orphaned upload staging %s", entry.Name())
	}
}

// stagingCleanupLoop sweeps staging hourly; the first sweep runs immediately
// (entries younger than stagingOrphanAge are skipped).
func (a *App) stagingCleanupLoop(ctx context.Context) {
	cleanupStaging(ctx)
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			cleanupStaging(ctx)
		}
	}
}
