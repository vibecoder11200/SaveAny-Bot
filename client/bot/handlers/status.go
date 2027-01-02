package handlers

import (
	"os"
	"time"

	"github.com/charmbracelet/log"
	"github.com/krau/SaveAny-Bot/common/i18n"
	"github.com/krau/SaveAny-Bot/common/i18n/i18nk"
	"github.com/krau/SaveAny-Bot/common/utils/dlutil"
	"github.com/krau/SaveAny-Bot/common/utils/fsutil"
	"github.com/krau/SaveAny-Bot/config"
	storcfg "github.com/krau/SaveAny-Bot/config/storage"
	"github.com/krau/SaveAny-Bot/core"
	"github.com/krau/SaveAny-Bot/database"
	"github.com/krau/SaveAny-Bot/settings"
	"github.com/krau/mygotg/dispatcher"
	"github.com/krau/mygotg/ext"
)

// handleStatusCmd reports the bot's operational state: version, uptime,
// workers, queue depth, cache and resume sizes, disk free for local roots,
// watch count and the database size. Global stats would leak deployment
// details to any whitelisted account, so the command is additionally gated
// to the FIRST whitelisted user (the deployment owner).
func handleStatusCmd(ctx *ext.Context, update *ext.Update) error {
	if owner := settings.OwnerChatID(ctx); owner == 0 || responsibleUserID(update) != owner {
		ctx.Reply(update, ext.ReplyTextString(i18n.T(i18nk.BotMsgStatusNotPermitted)), nil)
		return dispatcher.EndGroups
	}
	logger := log.FromContext(ctx)

	uptime := time.Since(core.StartTime()).Round(time.Second)
	queued := core.GetQueuedTasks(ctx)
	var running int
	for _, t := range core.GetRunningTasks(ctx) {
		if !t.Cancelled {
			running++
		}
	}
	watchCount, err := database.CountWatchChats(ctx)
	if err != nil {
		// A failed count is not zero: report the failure instead of showing a
		// number the database never produced.
		ctx.Reply(update, ext.ReplyTextString(i18n.T(i18nk.BotMsgHistoryErrorQuery, map[string]any{
			"Error": err.Error(),
		})), nil)
		return dispatcher.EndGroups
	}

	cachePath := config.C().Temp.BasePath
	// One walk feeds both sizes: the cache total and the resume-sidecar
	// subset (/status must not traverse the tree twice). v1 resume artifacts
	// are the .part/.bitmap sidecars under the cache dir; the fork's .resume
	// layout was not ported (locked decision).
	cacheSize, resumeSize := dirSizeReadout(cachePath, logger)
	dbSize := fileSizeOrNil(database.DBPath())

	type localRoot struct {
		name string
		path string
		free uint64
	}
	var roots []localRoot
	seenDisks := make(map[string]bool)
	addRoot := func(name, path string) {
		free, ok := diskFreeOf(path, logger)
		if !ok {
			return
		}
		id := diskIDOf(path, logger)
		if seenDisks[id] {
			return
		}
		seenDisks[id] = true
		roots = append(roots, localRoot{name: name, path: path, free: free})
	}
	addRoot(i18n.T(i18nk.BotMsgStatusCacheLabel), cachePath)
	for _, sc := range config.C().Storages {
		local, ok := sc.(*storcfg.LocalStorageConfig)
		if !ok {
			continue
		}
		addRoot(local.Name, local.BasePath)
	}

	storageRows := ""
	for _, r := range roots {
		storageRows += i18n.T(i18nk.BotMsgStatusDiskRow, map[string]any{
			"Name": r.name, "Path": r.path, "Free": dlutil.FormatSize(int64(r.free)),
		})
	}
	if storageRows == "" {
		storageRows = i18n.T(i18nk.BotMsgStatusNoLocalDisks)
	}

	dockerMode := config.Docker == "true"
	text := i18n.T(i18nk.BotMsgStatusBody, map[string]any{
		"Version":    config.Version,
		"Commit":     shortCommit(config.GitCommit),
		"Docker":     dockerMode,
		"Uptime":     uptime.String(),
		"Workers":    config.C().Workers,
		"Queued":     len(queued),
		"Running":    running,
		"CacheSize":  cacheSize,
		"ResumeSize": resumeSize,
		"DiskRows":   storageRows,
		"WatchCount": watchCount,
		"DBSize":     dbSize,
	})
	ctx.Reply(update, ext.ReplyTextString(text), nil)
	return dispatcher.EndGroups
}

// dirSizeReadout renders the cache total and the resume-sidecar subset from one
// walk, keeping /status responsive: the single-flight cache bounds the work, and
// any error degrades to "unknown" instead of failing the command.
func dirSizeReadout(path string, logger *log.Logger) (cacheSize, resumeSize string) {
	unknown := i18n.T(i18nk.BotMsgStatusUnknown)
	if path == "" {
		return unknown, unknown
	}
	summary, err := fsutil.DirSizeByKind(path)
	if err != nil {
		logger.Debugf("DirSizeByKind(%s): %v", path, err)
		return unknown, unknown
	}
	return dlutil.FormatSize(summary.Total), dlutil.FormatSize(summary.Resume)
}

func fileSizeOrNil(path string) string {
	if path == "" {
		return i18n.T(i18nk.BotMsgStatusUnknown)
	}
	info, err := os.Stat(path)
	if err != nil {
		return i18n.T(i18nk.BotMsgStatusUnknown)
	}
	return dlutil.FormatSize(info.Size())
}

// diskFreeOf reports free bytes on the filesystem of path; false when the
// syscall fails (path missing, unsupported fs).
func diskFreeOf(path string, logger *log.Logger) (uint64, bool) {
	free, err := fsutil.DiskFree(path)
	if err != nil {
		logger.Debugf("DiskFree(%s): %v", path, err)
		return 0, false
	}
	return free, true
}

// diskIDOf reports a filesystem identity for path. When the platform call
// fails it degrades to the path itself, so two unidentifiable roots never
// collapse into one /status row.
func diskIDOf(path string, logger *log.Logger) string {
	id, err := fsutil.DiskID(path)
	if err != nil {
		logger.Debugf("DiskID(%s): %v", path, err)
		return path
	}
	return id
}

func shortCommit(commit string) string {
	if len(commit) > 7 {
		return commit[:7]
	}
	return commit
}
