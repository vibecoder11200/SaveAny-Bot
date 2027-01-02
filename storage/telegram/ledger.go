package telegram

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path"

	"github.com/charmbracelet/log"
	"github.com/gotd/td/tg"
	"github.com/krau/SaveAny-Bot/client/registry"
	"github.com/krau/SaveAny-Bot/client/user"
	"github.com/krau/SaveAny-Bot/client/worker"
	"github.com/krau/SaveAny-Bot/database"
	"github.com/krau/SaveAny-Bot/pkg/storagetypes"
	"github.com/krau/mygotg/ext"
)

// ledgerPageSize bounds one ListFiles page. The console asks for more pages;
// Telegram has no directory listing at all, so the ledger is the only source.
const ledgerPageSize = 200

// clientKind names the account a message was sent through, so a later operation
// can prefer the account that owns it.
func clientKind(tctx *ext.Context) string {
	if tctx == nil {
		return ""
	}
	if bot := registry.BotContext(); bot != nil && tctx == bot {
		return "bot"
	}
	if live := user.GetCtx(); live != nil && tctx == live {
		return "userbot"
	}
	return "worker"
}

// resolveClient picks an account that can act on a chat. The console request has
// no Telegram client of its own, so the operation borrows one: the bot first,
// then the userbot, then any running worker that can resolve the peer. Nothing
// usable means not_supported, never a silent no-op.
func (t *Telegram) resolveClient(ctx context.Context, chatID int64) (*ext.Context, string, error) {
	type candidate struct {
		kind string
		ext  *ext.Context
	}
	candidates := []candidate{{kind: "bot", ext: registry.BotContext()}, {kind: "userbot", ext: user.GetCtx()}}
	for _, ref := range worker.RunningClients() {
		candidates = append(candidates, candidate{kind: "worker", ext: ref.Ext})
	}
	for _, entry := range candidates {
		if entry.ext == nil {
			continue
		}
		if peer := ensureInputPeer(entry.ext, chatID); peer != nil && !peer.Zero() {
			return entry.ext, entry.kind, nil
		}
	}
	return nil, "", fmt.Errorf("%w: no Telegram client can act on chat %d", storagetypes.ErrNotSupported, chatID)
}

// recordDelivered persists what a send produced. When the send result carried
// one id per path, every path is mapped to its message; otherwise the rows are
// stored unmapped and every mutating operation on them reports not_supported.
// An album is recorded as one media group so a single path can be deleted
// without touching its siblings.
func (t *Telegram) recordDelivered(
	ctx context.Context,
	tctx *ext.Context,
	chatID int64,
	paths []string,
	ids []int64,
	size int64,
) {
	storageID := t.dbID()
	if storageID == 0 || len(paths) == 0 {
		return
	}
	kind := clientKind(tctx)
	if len(ids) != len(paths) {
		log.FromContext(ctx).Warnf(
			"Telegram returned %d message id(s) for %d path(s); recording them as unmapped",
			len(ids), len(paths),
		)
		for _, storagePath := range paths {
			if storagePath == "" {
				continue
			}
			if err := database.SaveTelegramSent(ctx, storageID, storagePath, chatID, 0, 0, size, kind); err != nil {
				log.FromContext(ctx).Warnf("Failed to record telegram path %s: %v", storagePath, err)
			}
		}
		return
	}
	groupID := uint(0)
	if len(paths) > 1 {
		id, err := database.CreateTelegramMediaGroup(ctx, storageID, chatID, ids, paths)
		if err != nil {
			log.FromContext(ctx).Warnf("Failed to record telegram media group: %v", err)
		}
		groupID = id
	}
	for index, storagePath := range paths {
		if storagePath == "" {
			continue
		}
		if err := database.SaveTelegramSent(ctx, storageID, storagePath, chatID, ids[index], groupID, size, kind); err != nil {
			log.FromContext(ctx).Warnf("Failed to record telegram path %s: %v", storagePath, err)
			continue
		}
		storagetypes.RecordSend(ctx, storagetypes.SendRecord{
			Path:          storagePath,
			ChatID:        chatID,
			MessageID:     ids[index],
			GroupPosition: index,
		})
	}
}

// ListFiles implements StorageListable from the ledger. The paths this storage
// saved are the only listing Telegram can provide.
func (t *Telegram) ListFiles(ctx context.Context, dirPath string) ([]storagetypes.FileInfo, error) {
	infos, _, err := t.ListFilesPage(ctx, dirPath, 0, 0)
	return infos, err
}

// ListFilesPage lists one page of ledger rows under dirPath. offset is the
// number of rows to skip, limit the page size (bounded by ledgerPageSize).
func (t *Telegram) ListFilesPage(ctx context.Context, dirPath string, limit, offset int) ([]storagetypes.FileInfo, int64, error) {
	storageID := t.dbID()
	if storageID == 0 {
		return nil, 0, fmt.Errorf("%w: telegram storage %s cannot resolve its database id", storagetypes.ErrStorageIDUnbound, t.config.Name)
	}
	if limit <= 0 || limit > ledgerPageSize {
		limit = ledgerPageSize
	}
	rows, total, err := database.ListTelegramSaved(ctx, storageID, dirPath, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	infos := make([]storagetypes.FileInfo, 0, len(rows))
	for _, row := range rows {
		infos = append(infos, storagetypes.FileInfo{
			Name:    path.Base(row.StoragePath),
			Path:    row.StoragePath,
			Size:    row.Size,
			ModTime: row.CreatedAt,
		})
	}
	return infos, total, nil
}

// Stat implements StorageStatter from the ledger.
func (t *Telegram) Stat(ctx context.Context, storagePath string) (storagetypes.FileInfo, error) {
	storageID := t.dbID()
	if storageID == 0 {
		return storagetypes.FileInfo{}, fmt.Errorf("%w: telegram storage %s cannot resolve its database id", storagetypes.ErrStorageIDUnbound, t.config.Name)
	}
	clean := path.Clean(storagePath)
	row, err := database.GetTelegramSaved(ctx, storageID, clean)
	if err != nil {
		return storagetypes.FileInfo{}, err
	}
	return storagetypes.FileInfo{
		Name:    path.Base(clean),
		Path:    clean,
		Size:    row.Size,
		ModTime: row.CreatedAt,
	}, nil
}

// CanMutate reports whether one ledger path has a recorded message id. A path
// saved before the mapping existed, or whose send result carried no id, is
// readable but not changeable: the console hides its actions on this answer.
func (t *Telegram) CanMutate(ctx context.Context, storagePath string) (bool, error) {
	storageID := t.dbID()
	if storageID == 0 {
		return false, nil
	}
	row, err := database.GetTelegramSaved(ctx, storageID, path.Clean(storagePath))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return row.Mapped && row.MessageID != 0, nil
}

// Delete removes exactly one mapped message and its ledger row. An unmapped row
// is refused: guessing which message holds the file could delete a sibling.
func (t *Telegram) Delete(ctx context.Context, storagePath string) error {
	storageID := t.dbID()
	if storageID == 0 {
		return fmt.Errorf("%w: telegram storage %s cannot resolve its database id", storagetypes.ErrStorageIDUnbound, t.config.Name)
	}
	clean := path.Clean(storagePath)
	row, err := database.GetTelegramSaved(ctx, storageID, clean)
	if err != nil {
		return err
	}
	if err := t.deleteMessage(ctx, row); err != nil {
		return err
	}
	if err := database.DeleteTelegramSavedPath(ctx, storageID, clean); err != nil {
		return err
	}
	users, err := database.DeleteDedupByPath(ctx, storageID, clean)
	if err != nil {
		log.FromContext(ctx).Warnf("Failed to purge dedup rows for %s: %v", clean, err)
	} else if len(users) > 0 {
		log.FromContext(ctx).Infof("Deleted %s and the dedup entries of user(s) %v", clean, users)
	}
	return nil
}

// deleteMessage removes the one message a mapped ledger row points at.
func (t *Telegram) deleteMessage(ctx context.Context, row *database.TelegramSavedFile) error {
	if !row.Mapped || row.MessageID == 0 {
		return fmt.Errorf("%w: %s has no recorded message id", storagetypes.ErrNotSupported, row.StoragePath)
	}
	tctx, _, err := t.resolveClient(ctx, row.ChatID)
	if err != nil {
		return err
	}
	if _, err := tctx.Raw.MessagesDeleteMessages(ctx, &tg.MessagesDeleteMessagesRequest{
		Revoke: true,
		ID:     []int{int(row.MessageID)},
	}); err != nil {
		return fmt.Errorf("failed to delete message %d: %w", row.MessageID, err)
	}
	return nil
}

// forward copies one message into the storage's destination chat and returns the
// new message id.
func (t *Telegram) forward(ctx context.Context, tctx *ext.Context, chatID, messageID int64) (int64, error) {
	peer := ensureInputPeer(tctx, chatID)
	if peer == nil || peer.Zero() {
		return 0, fmt.Errorf("%w: cannot resolve chat %d", storagetypes.ErrNotSupported, chatID)
	}
	updates, err := tctx.Raw.MessagesForwardMessages(ctx, &tg.MessagesForwardMessagesRequest{
		FromPeer: peer,
		ToPeer:   peer,
		ID:       []int{int(messageID)},
		RandomID: []int64{rand.Int63()},
	})
	if err != nil {
		return 0, fmt.Errorf("failed to forward message %d: %w", messageID, err)
	}
	ids := storagetypes.DeliveredMessageIDs(updates)
	if len(ids) != 1 {
		return 0, fmt.Errorf("%w: telegram returned %d message id(s) for one forward", storagetypes.ErrNotSupported, len(ids))
	}
	return ids[0], nil
}

// Copy implements StorageCopier by forwarding the mapped message. The new row is
// written before anything is removed, so a failure cannot leave an untracked
// message behind.
func (t *Telegram) Copy(ctx context.Context, sourcePath, targetPath string, overwrite bool) (string, error) {
	storageID := t.dbID()
	if storageID == 0 {
		return "", fmt.Errorf("%w: telegram storage %s cannot resolve its database id", storagetypes.ErrStorageIDUnbound, t.config.Name)
	}
	source := path.Clean(sourcePath)
	target := path.Clean(targetPath)
	if source == target {
		return source, nil
	}
	row, err := database.GetTelegramSaved(ctx, storageID, source)
	if err != nil {
		return "", err
	}
	if !row.Mapped || row.MessageID == 0 {
		return "", fmt.Errorf("%w: %s has no recorded message id", storagetypes.ErrNotSupported, source)
	}
	if _, err := database.GetTelegramSaved(ctx, storageID, target); err == nil {
		if !overwrite {
			return "", fmt.Errorf("%w: %s", storagetypes.ErrAlreadyExists, target)
		}
		if err := t.Delete(ctx, target); err != nil {
			return "", fmt.Errorf("failed to replace %s: %w", target, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	tctx, kind, err := t.resolveClient(ctx, row.ChatID)
	if err != nil {
		return "", err
	}
	messageID, err := t.forward(ctx, tctx, row.ChatID, row.MessageID)
	if err != nil {
		return "", err
	}
	if err := database.SaveTelegramSent(ctx, storageID, target, row.ChatID, messageID, 0, row.Size, kind); err != nil {
		// The message exists but nothing points at it: remove it again instead
		// of leaving an untracked file in the chat.
		if _, delErr := tctx.Raw.MessagesDeleteMessages(ctx, &tg.MessagesDeleteMessagesRequest{
			Revoke: true,
			ID:     []int{int(messageID)},
		}); delErr != nil {
			log.FromContext(ctx).Warnf("Failed to remove untracked forwarded message %d: %v", messageID, delErr)
		}
		return "", err
	}
	storagetypes.RecordSend(ctx, storagetypes.SendRecord{Path: target, ChatID: row.ChatID, MessageID: messageID})
	return target, nil
}

// Move implements StorageMover as copy followed by delete, with an intent row so
// an interrupted move is finished on the next start.
func (t *Telegram) Move(ctx context.Context, sourcePath, targetPath string, overwrite bool) (string, error) {
	storageID := t.dbID()
	if storageID == 0 {
		return "", fmt.Errorf("%w: telegram storage %s cannot resolve its database id", storagetypes.ErrStorageIDUnbound, t.config.Name)
	}
	source := path.Clean(sourcePath)
	target := path.Clean(targetPath)
	if source == target {
		return source, nil
	}
	if err := database.RecordFileMoveIntent(ctx, storageID, source, target, overwrite); err != nil {
		return "", err
	}
	if _, err := t.Copy(ctx, source, target, overwrite); err != nil {
		if clearErr := database.ClearFileMoveIntent(ctx, storageID, source); clearErr != nil {
			log.FromContext(ctx).Warnf("Failed to clear move intent after a failed copy: %v", clearErr)
		}
		return "", err
	}
	row, err := database.GetTelegramSaved(ctx, storageID, source)
	if err == nil {
		if err := t.deleteMessage(ctx, row); err != nil {
			// The intent stays: the object exists twice and ResumeMoves
			// finishes the delete once the client is available again.
			return "", err
		}
	}
	if err := database.DeleteTelegramSavedPath(ctx, storageID, source); err != nil {
		return "", err
	}
	if _, err := database.RewriteDedupPath(ctx, storageID, source, target); err != nil {
		log.FromContext(ctx).Warnf("Failed to rewrite dedup rows %s -> %s: %v", source, target, err)
	}
	if err := database.ClearFileMoveIntent(ctx, storageID, source); err != nil {
		log.FromContext(ctx).Warnf("Failed to clear move intent for %s: %v", source, err)
	}
	return target, nil
}

// ResumeMoves finishes moves interrupted between their copy and delete. The
// intent is written before the forward, so a target row that exists while the
// source row still does is our copy, and the source message can be removed.
func (t *Telegram) ResumeMoves(ctx context.Context) error {
	storageID := t.dbID()
	if storageID == 0 {
		return nil
	}
	intents, err := database.ListFileMoveIntents(ctx, storageID)
	if err != nil {
		return err
	}
	for _, intent := range intents {
		if _, err := t.resumeMove(ctx, intent); err != nil {
			log.FromContext(ctx).Warnf("Failed to resume move %s -> %s: %v", intent.SourcePath, intent.TargetPath, err)
		}
	}
	return nil
}

func (t *Telegram) resumeMove(ctx context.Context, intent database.FileMoveIntent) (bool, error) {
	_, sourceErr := database.GetTelegramSaved(ctx, t.dbID(), intent.SourcePath)
	_, targetErr := database.GetTelegramSaved(ctx, t.dbID(), intent.TargetPath)
	switch {
	case errors.Is(sourceErr, os.ErrNotExist) && errors.Is(targetErr, os.ErrNotExist):
	case errors.Is(sourceErr, os.ErrNotExist):
		// Already moved.
	case sourceErr != nil:
		return false, sourceErr
	case errors.Is(targetErr, os.ErrNotExist):
		if _, err := t.Move(ctx, intent.SourcePath, intent.TargetPath, intent.Overwrite); err != nil {
			return false, err
		}
		return true, nil
	case targetErr != nil:
		return false, targetErr
	default:
		row, err := database.GetTelegramSaved(ctx, t.dbID(), intent.SourcePath)
		if err != nil {
			return false, err
		}
		if err := t.deleteMessage(ctx, row); err != nil {
			return false, err
		}
		if err := database.DeleteTelegramSavedPath(ctx, t.dbID(), intent.SourcePath); err != nil {
			return false, err
		}
		if _, err := database.RewriteDedupPath(ctx, t.dbID(), intent.SourcePath, intent.TargetPath); err != nil {
			log.FromContext(ctx).Warnf("Failed to rewrite dedup rows %s -> %s: %v", intent.SourcePath, intent.TargetPath, err)
		}
	}
	if err := database.ClearFileMoveIntent(ctx, intent.StorageID, intent.SourcePath); err != nil {
		return false, err
	}
	return true, nil
}
