package shortcut

import (
	"context"
	"fmt"
	"path"
	"strings"

	"github.com/charmbracelet/log"
	"github.com/gotd/td/tg"
	"github.com/krau/SaveAny-Bot/client/bot/handlers/utils/conflictutil"
	"github.com/krau/SaveAny-Bot/client/bot/handlers/utils/mediautil"
	"github.com/krau/SaveAny-Bot/client/bot/handlers/utils/msgelem"
	"github.com/krau/SaveAny-Bot/client/bot/handlers/utils/ruleutil"
	"github.com/krau/SaveAny-Bot/common/i18n"
	"github.com/krau/SaveAny-Bot/common/i18n/i18nk"
	"github.com/krau/SaveAny-Bot/common/utils/tgutil"
	"github.com/krau/SaveAny-Bot/config"
	"github.com/krau/SaveAny-Bot/core"
	"github.com/krau/SaveAny-Bot/core/tasks/batchtfile"
	tftask "github.com/krau/SaveAny-Bot/core/tasks/tfile"
	"github.com/krau/SaveAny-Bot/database"
	"github.com/krau/SaveAny-Bot/pkg/enums/tasktype"
	"github.com/krau/SaveAny-Bot/pkg/tcbdata"
	"github.com/krau/SaveAny-Bot/pkg/tfile"
	"github.com/krau/SaveAny-Bot/storage"
	"github.com/krau/mygotg/dispatcher"
	"github.com/krau/mygotg/ext"
	"github.com/rs/xid"
)

func CreateAndAddTGFileTaskWithEdit(ctx *ext.Context, userID, chatID int64, stor storage.Storage, dirPath string, file tfile.TGFileMessage, trackMsgID int, ownerID uint, conflictStrategy ...string) error {
	logger := log.FromContext(ctx)
	strategy := selectedConflictStrategy(conflictStrategy)
	user, err := database.GetUserByChatID(ctx, userID)
	if err != nil {
		logger.Errorf("Failed to get user by chat ID: %s", err)
		ctx.EditMessage(chatID, &tg.MessagesEditMessageRequest{
			ID: trackMsgID,
			Message: i18n.T(i18nk.BotMsgCommonErrorGetUserWithErrFailed, map[string]any{
				"Error": err.Error(),
			}),
		})
		return dispatcher.EndGroups
	}
	strategy = conflictutil.ResolveStrategy(user, strategy)
	if user.ApplyRule && user.Rules != nil {
		matched, matchedStorageName, matchedDirPath := ruleutil.ApplyRule(ctx, user.Rules, ruleutil.NewInput(file))
		if !matched {
			goto startCreateTask
		}
		dirPath = matchedDirPath.Resolve(dirPath)
		if matchedStorageName.Usable() {
			stor, err = storage.GetStorageByUserIDAndName(ctx, user.ChatID, matchedStorageName.String())
			if err != nil {
				logger.Errorf("Failed to get storage by user ID and name: %s", err)
				ctx.EditMessage(chatID, &tg.MessagesEditMessageRequest{
					ID: trackMsgID,
					Message: i18n.T(i18nk.BotMsgCommonErrorGetStorageFailed, map[string]any{
						"Error": err.Error(),
					}),
				})
				return dispatcher.EndGroups
			}
		}
	}
startCreateTask:
	storagePath := path.Join(dirPath, file.Name())
	if strategy == tcbdata.ConflictStrategyAsk || strategy == tcbdata.ConflictStrategySkip {
		exists, err := stor.Exists(ctx, storagePath)
		if err != nil {
			return fmt.Errorf("failed to check storage path %s: %w", storagePath, err)
		}
		if exists && strategy == tcbdata.ConflictStrategyAsk {
			return promptTGFileConflictStrategy(ctx, chatID, stor.Name(), dirPath, []tfile.TGFileMessage{file}, false, false, []string{conflictutil.FormatPath(stor.Name(), storagePath)}, trackMsgID)
		}
		if exists {
			ctx.EditMessage(chatID, &tg.MessagesEditMessageRequest{
				ID: trackMsgID,
				Message: i18n.T(i18nk.BotMsgCommonInfoAllConflictFilesSkipped, map[string]any{
					"Skipped": file.Name(),
				}),
				ReplyMarkup: nil,
			})
			return dispatcher.EndGroups
		}
	}
	injectCtx := tgutil.ExtWithContext(ctx.Context, ctx)
	if strategy == tcbdata.ConflictStrategyOverwrite {
		injectCtx = storage.WithOverwrite(injectCtx)
	}
	taskid := xid.New().String()
	task, err := tftask.NewTGFileTask(taskid, injectCtx, file, stor, storagePath,
		tftask.NewProgressTrack(
			trackMsgID,
			chatID),
		user.ID, ownerID)
	if err != nil {
		logger.Errorf("create task failed: %s", err)
		ctx.EditMessage(chatID, &tg.MessagesEditMessageRequest{
			ID: trackMsgID,
			Message: i18n.T(i18nk.BotMsgCommonErrorTaskCreateFailed, map[string]any{
				"Error": err.Error(),
			}),
		})
		return dispatcher.EndGroups
	}
	if err := core.AddTask(injectCtx, task); err != nil {
		logger.Errorf("add task failed: %s", err)
		ctx.EditMessage(chatID, &tg.MessagesEditMessageRequest{
			ID: trackMsgID,
			Message: i18n.T(i18nk.BotMsgCommonErrorTaskAddFailed, map[string]any{
				"Error": err.Error(),
			}),
		})
		return dispatcher.EndGroups
	}
	text, entities := msgelem.BuildTaskAddedEntities(ctx, file.Name(), core.GetLength(injectCtx))
	ctx.EditMessage(chatID, &tg.MessagesEditMessageRequest{
		ID:       trackMsgID,
		Message:  text,
		Entities: entities,
	})

	return dispatcher.EndGroups
}

type BatchTaskOptions struct {
	ConflictStrategy string
	MergeBatch       bool
}

func CreateAndAddBatchTGFileTaskWithEdit(ctx *ext.Context, userID, chatID int64, stor storage.Storage, dirPath string, files []tfile.TGFileMessage, trackMsgID int, ownerID uint, conflictStrategy ...string) error {
	return CreateAndAddBatchTGFileTaskWithOptions(ctx, userID, chatID, stor, dirPath, files, trackMsgID, BatchTaskOptions{
		ConflictStrategy: selectedConflictStrategy(conflictStrategy),
	}, ownerID)
}

func CreateAndAddBatchTGFileTaskWithOptions(ctx *ext.Context, userID, chatID int64, stor storage.Storage, dirPath string, files []tfile.TGFileMessage, trackMsgID int, opts BatchTaskOptions, ownerID uint) error {
	logger := log.FromContext(ctx)
	strategy := opts.ConflictStrategy
	mergeBatch := opts.MergeBatch && len(files) > 1
	user, err := database.GetUserByChatID(ctx, userID)
	if err != nil {
		logger.Errorf("Failed to get user by chat ID: %s", err)
		ctx.EditMessage(chatID, &tg.MessagesEditMessageRequest{
			ID: trackMsgID,
			Message: i18n.T(i18nk.BotMsgCommonErrorGetUserWithErrFailed, map[string]any{
				"Error": err.Error(),
			}),
		})
		return dispatcher.EndGroups
	}
	strategy = conflictutil.ResolveStrategy(user, strategy)
	files = mediautil.ApplyAlbumCaptions(ctx, user, files)

	useRule := user.ApplyRule && user.Rules != nil

	applyRule := func(file tfile.TGFileMessage) (bool, string, ruleutil.MatchedDirPath) {
		if !useRule {
			return false, stor.Name(), ruleutil.MatchedDirPath(dirPath)
		}
		matched, storName, dirP := ruleutil.ApplyRule(ctx, user.Rules, ruleutil.NewInput(file, ruleutil.WithTreatAsAlbum(mergeBatch)))
		if !matched {
			return false, stor.Name(), ruleutil.MatchedDirPath(dirPath)
		}
		storname := storName.String()
		if !storName.Usable() {
			storname = stor.Name()
		}
		return true, storname, dirP
	}

	skipped := make([]string, 0)
	conflicts := make([]string, 0)
	elems := make([]batchtfile.TaskElement, 0, len(files))
	type albumFile struct {
		file    tfile.TGFileMessage
		storage storage.Storage
		dirPath string
	}
	albumFiles := make(map[int64][]albumFile, 0)
	for _, file := range files {
		ruleMatched, storName, matchedDirPath := applyRule(file)
		fileStor := stor
		if storName != stor.Name() && storName != "" {
			fileStor, err = storage.GetStorageByUserIDAndName(ctx, user.ChatID, storName)
			if err != nil {
				logger.Errorf("Failed to get storage by user ID and name: %s", err)
				ctx.EditMessage(chatID, &tg.MessagesEditMessageRequest{
					ID: trackMsgID,
					Message: i18n.T(i18nk.BotMsgCommonErrorGetStorageFailed, map[string]any{
						"Error": err.Error(),
					}),
				})
				return dispatcher.EndGroups
			}
		}
		// Batch creation-time dedup pre-check: files the caller's ledger already
		// holds for the resolved storage are dropped before the task exists and
		// surface in the creation message's skipped list (fork UX). Overwrite
		// never skips — execute-time hooks still hash and record under it.
		if strategy != tcbdata.ConflictStrategyOverwrite && DedupSkipAtCreation(ctx, user.ID, fileStor, file) {
			skipped = append(skipped, file.Name())
			continue
		}
		groupId, isGroup := file.Message().GetGroupedID()
		useMergedDir := mergeBatch && (!ruleMatched || matchedDirPath == "" || matchedDirPath.NeedNewForAlbum())
		useAlbumDir := matchedDirPath.NeedNewForAlbum() && isGroup && groupId != 0
		if !useMergedDir && !useAlbumDir {
			storPath := path.Join(matchedDirPath.Resolve(dirPath), file.Name())
			if strategy == tcbdata.ConflictStrategyAsk || strategy == tcbdata.ConflictStrategySkip {
				exists, err := fileStor.Exists(ctx, storPath)
				if err != nil {
					return fmt.Errorf("failed to check storage path %s: %w", storPath, err)
				}
				if exists && strategy == tcbdata.ConflictStrategyAsk {
					conflicts = append(conflicts, conflictutil.FormatPath(fileStor.Name(), storPath))
					continue
				}
				if exists {
					skipped = append(skipped, file.Name())
					continue
				}
			}
			elem, err := batchtfile.NewTaskElement(fileStor, storPath, file)
			if err != nil {
				logger.Errorf("Failed to create task element: %s", err)
				ctx.EditMessage(chatID, &tg.MessagesEditMessageRequest{
					ID: trackMsgID,
					Message: i18n.T(i18nk.BotMsgCommonErrorTaskCreateFailed, map[string]any{
						"Error": err.Error(),
					}),
				})
				return dispatcher.EndGroups
			}
			elems = append(elems, *elem)
		} else {
			bucketKey := groupId
			if useMergedDir {
				bucketKey = 0
			}
			if _, ok := albumFiles[bucketKey]; !ok {
				albumFiles[bucketKey] = make([]albumFile, 0)
			}
			albumFiles[bucketKey] = append(albumFiles[bucketKey], albumFile{
				file:    file,
				storage: fileStor,
				dirPath: dirPath,
			})
		}
	}
	for _, afiles := range albumFiles {
		if len(afiles) == 1 {
			af := afiles[0]
			storPath := path.Join(af.dirPath, af.file.Name())
			if strategy == tcbdata.ConflictStrategyAsk || strategy == tcbdata.ConflictStrategySkip {
				exists, err := af.storage.Exists(ctx, storPath)
				if err != nil {
					return fmt.Errorf("failed to check storage path %s: %w", storPath, err)
				}
				if exists && strategy == tcbdata.ConflictStrategyAsk {
					conflicts = append(conflicts, conflictutil.FormatPath(af.storage.Name(), storPath))
					continue
				}
				if exists {
					skipped = append(skipped, af.file.Name())
					continue
				}
			}
			elem, err := batchtfile.NewTaskElement(af.storage, storPath, af.file)
			if err != nil {
				logger.Errorf("Failed to create task element for album file: %s", err)
				ctx.EditMessage(chatID, &tg.MessagesEditMessageRequest{
					ID: trackMsgID,
					Message: i18n.T(i18nk.BotMsgCommonErrorTaskCreateFailed, map[string]any{
						"Error": err.Error(),
					}),
				})
				return dispatcher.EndGroups
			}
			elems = append(elems, *elem)
			continue
		}
		// The new directory is named after the first file of the bucket and
		// is created on every storage that bucket files resolve to. Rules are
		// per file, so a merge-forward window can legitimately span storages;
		// the old code collapsed every element onto the first file's storage.
		albumDir := strings.TrimSuffix(path.Base(afiles[0].file.Name()), path.Ext(afiles[0].file.Name()))
		if albumDir == "" {
			albumDir = "album"
		}
		type storageGroup struct {
			stor  storage.Storage
			files []albumFile
		}
		groupOrder := make([]string, 0, len(afiles))
		groups := make(map[string]*storageGroup, len(afiles))
		for _, af := range afiles {
			key := af.storage.Name()
			group, ok := groups[key]
			if !ok {
				group = &storageGroup{stor: af.storage}
				groups[key] = group
				groupOrder = append(groupOrder, key)
			}
			group.files = append(group.files, af)
		}
		for _, key := range groupOrder {
			group := groups[key]
			for _, af := range group.files {
				afstorPath := path.Join(af.dirPath, albumDir, af.file.Name())
				if strategy == tcbdata.ConflictStrategyAsk || strategy == tcbdata.ConflictStrategySkip {
					exists, err := group.stor.Exists(ctx, afstorPath)
					if err != nil {
						return fmt.Errorf("failed to check storage path %s: %w", afstorPath, err)
					}
					if exists && strategy == tcbdata.ConflictStrategyAsk {
						conflicts = append(conflicts, conflictutil.FormatPath(group.stor.Name(), afstorPath))
						continue
					}
					if exists {
						skipped = append(skipped, af.file.Name())
						continue
					}
				}
				elem, err := batchtfile.NewTaskElement(group.stor, afstorPath, af.file)
				if err != nil {
					logger.Errorf("Failed to create task element for album file: %s", err)
					ctx.EditMessage(chatID, &tg.MessagesEditMessageRequest{
						ID: trackMsgID,
						Message: i18n.T(i18nk.BotMsgCommonErrorTaskCreateFailed, map[string]any{
							"Error": err.Error(),
						}),
					})
					return dispatcher.EndGroups
				}
				elems = append(elems, *elem)
			}
		}
	}

	if strategy == tcbdata.ConflictStrategyAsk && len(conflicts) > 0 {
		return promptTGFileConflictStrategy(ctx, chatID, stor.Name(), dirPath, files, true, mergeBatch, conflicts, trackMsgID)
	}

	injectCtx := tgutil.ExtWithContext(ctx.Context, ctx)
	if strategy == tcbdata.ConflictStrategyOverwrite {
		injectCtx = storage.WithOverwrite(injectCtx)
	}
	if len(elems) == 0 {
		ctx.EditMessage(chatID, &tg.MessagesEditMessageRequest{
			ID: trackMsgID,
			Message: i18n.T(i18nk.BotMsgCommonInfoAllConflictFilesSkipped, map[string]any{
				"Skipped": strings.Join(skipped, "\n"),
			}),
			ReplyMarkup: nil,
		})
		return dispatcher.EndGroups
	}
	taskid := xid.New().String()
	task := batchtfile.NewBatchTGFileTask(taskid, injectCtx, elems, batchtfile.NewProgressTrackerWithSkipped(trackMsgID, chatID, skipped), true, user.ID, ownerID)
	if err := core.AddTask(injectCtx, task); err != nil {
		logger.Errorf("Failed to add batch task: %s", err)
		ctx.EditMessage(chatID, &tg.MessagesEditMessageRequest{
			ID: trackMsgID,
			Message: i18n.T(i18nk.BotMsgCommonErrorTaskAddFailed, map[string]any{
				"Error": err.Error(),
			}),
		})
		return dispatcher.EndGroups
	}
	ctx.EditMessage(chatID, &tg.MessagesEditMessageRequest{
		ID:          trackMsgID,
		Message:     buildBatchAddedMessage(len(elems), skipped),
		ReplyMarkup: nil,
	})
	return dispatcher.EndGroups
}

func promptTGFileConflictStrategy(ctx *ext.Context, chatID int64, storageName, dirPath string, files []tfile.TGFileMessage, asBatch, mergeBatch bool, conflicts []string, trackMsgID int) error {
	markup, err := msgelem.BuildConflictStrategyMarkup(tcbdata.Add{
		TaskType:          tasktype.TaskTypeTgfiles,
		SelectedStorageID: config.C().GetStorageIDByName(storageName),
		SettedDir:         true,
		SelectedDirPath:   dirPath,
		Files:             files,
		AsBatch:           asBatch,
		MergeBatch:        mergeBatch,
	})
	if err != nil {
		return err
	}
	ctx.EditMessage(chatID, &tg.MessagesEditMessageRequest{
		ID:          trackMsgID,
		Message:     i18n.T(i18nk.BotMsgCommonPromptSelectConflictStrategy, map[string]any{"Files": conflictutil.FormatPaths(conflicts)}),
		ReplyMarkup: markup,
	})
	return dispatcher.EndGroups
}

func selectedConflictStrategy(strategies []string) string {
	if len(strategies) == 0 {
		return ""
	}
	return strategies[0]
}

func buildBatchAddedMessage(count int, skipped []string) string {
	if len(skipped) == 0 {
		return i18n.T(i18nk.BotMsgCommonInfoBatchTasksAdded, map[string]any{
			"Count": count,
		})
	}
	return i18n.T(i18nk.BotMsgCommonInfoBatchTasksAddedWithSkipped, map[string]any{
		"Count":   count,
		"Skipped": strings.Join(skipped, "\n"),
	})
}

// dedupSkipAtCreation is the batch creation-time dedup pre-check: it
// reports whether the caller's ledger already holds the file (by Telegram
// file-unique-id) under the resolved storage. Dedup is disabled without a
// user scope (userID == 0, e.g. API-created flows) and for sources without
// a file id; DedupHasFileID fails open, so a ledger error saves the file
// rather than blocking it.
func DedupSkipAtCreation(ctx context.Context, userID uint, stor storage.Storage, file tfile.TGFileMessage) bool {
	if userID == 0 {
		return false
	}
	fid := file.FileUniqueID()
	if fid == "" {
		return false
	}
	return database.DedupHasFileID(ctx, userID, storage.ID(stor), fid)
}
