package handlers

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/log"
	"github.com/gotd/td/tg"
	userclient "github.com/krau/SaveAny-Bot/client/user"
	"github.com/krau/SaveAny-Bot/common/i18n"
	"github.com/krau/SaveAny-Bot/common/i18n/i18nk"
	"github.com/krau/SaveAny-Bot/common/utils/tgutil"
	"github.com/krau/SaveAny-Bot/database"
	"github.com/krau/SaveAny-Bot/pkg/tcbdata"
	"github.com/krau/SaveAny-Bot/pkg/tfile"
	"github.com/krau/SaveAny-Bot/storage/telegram"
	"github.com/krau/mygotg/ext"
)

// Catch-up bounds. The per-boot cap bounds the work one restart picks up
// (older messages stay for manual /save); the wall-clock budget bounds the
// whole per-watch run — FLOOD_WAIT is already retried by the userbot's
// middleware (floodwait.NewSimpleWaiter), so NO manual flood wrapper is
// added here: stacking one would multiply the waits into an hour-long stall.
const (
	watchCatchUpCap      = 500
	watchCatchUpPageSize = 100
	watchCatchUpBudget   = 10 * time.Minute
	watchCatchUpPacing   = time.Second

	// Boot-run ceilings across ALL watches: without them, N watches backfill
	// up to N*watchCatchUpCap files back-to-back at boot, flooding the task
	// queue and the rate limiter at once. The file cap bounds the total
	// enqueue volume (a watch may overshoot it by at most its own per-run
	// cap; the remainder waits for the next boot, cursors untouched); the
	// wall-clock cap bounds how long boot may spend catching up.
	watchCatchUpBootFileCap = watchCatchUpCap
	watchCatchUpBootWallCap = 30 * time.Minute
)

// watchCatchUpCounters observes intake outcomes during one catch-up run.
// The fed/resolved pairs (singlesFed vs singles, groupFilesFed vs
// albumResolved) gate the post-flush cursor advance: a message that was fed
// but never reached a resolved outcome — enqueued, dedup-skipped or
// deterministically filtered — must stay re-fetchable. The enqueue fields
// (singles, albumFiles, albumTasks) additionally keep the summary honest.
type watchCatchUpCounters struct {
	singlesFed    atomic.Int64
	singles       atomic.Int64
	albumResolved atomic.Int64
	albumFiles    atomic.Int64
	albumTasks    atomic.Int64
}

// watchCatchUpResult summarizes one watch's backfill run.
type watchCatchUpResult struct {
	ChatID  int64
	Fetched int
	Capped  bool
	Err     error
}

// enqueueCount reports how many files were durably enqueued (singles tasks
// plus album members inside batch tasks).
func (c *watchCatchUpCounters) enqueueCount() int {
	return int(c.singles.Load() + c.albumFiles.Load())
}

// historyFetchPage returns one raw getHistory batch: up to
// watchCatchUpPageSize messages NEWER than the anchor, in Telegram's
// descending order.
type historyFetchPage func(offsetID int) ([]*tg.Message, error)

// planWatchCatchUpPages walks history from the cursor forward (ascending)
// using only real message IDs as anchors — never ID arithmetic. It stops on
// a short batch (caught up), on the cap (capped=true — older messages are
// left for a later boot / manual /save), on a stalled anchor, or on a fetch
// error (returned as-is with the messages collected so far).
func planWatchCatchUpPages(fetch historyFetchPage, cursor, capMsgs int) ([]*tg.Message, bool, error) {
	return planPagesWithSize(fetch, cursor, capMsgs, watchCatchUpPageSize)
}

// planPagesWithSize is planWatchCatchUpPages with an injectable page size,
// so tests can serve small pages.
func planPagesWithSize(fetch historyFetchPage, cursor, capMsgs, pageSize int) ([]*tg.Message, bool, error) {
	var collected []*tg.Message
	capped := false
	offset := cursor
	for {
		if len(collected) >= capMsgs {
			capped = true
			break
		}
		batch, err := fetch(offset)
		if err != nil {
			return collected, capped, err
		}
		if len(batch) == 0 {
			break
		}
		// Telegram returns descending (newest first): reverse so the
		// intake sees messages in posting order.
		for i := len(batch) - 1; i >= 0; i-- {
			msg := batch[i]
			if msg == nil || msg.ID <= cursor {
				continue
			}
			collected = append(collected, msg)
		}
		if len(batch) < pageSize {
			break
		}
		newest := batch[0].ID
		if newest <= offset {
			// The anchor did not advance: stop instead of re-fetching the
			// same window forever.
			break
		}
		offset = newest
	}
	if len(collected) > capMsgs {
		collected = collected[:capMsgs]
	}
	return collected, capped, nil
}

// RunWatchCatchUp backfills every watch after boot: first-boot watches get
// their cursor initialized to the newest message (NO historical backfill —
// owner decision), existing watches fetch what they missed while offline
// through the SAME intake as live events.
// fetchResolve returns the client context used to fetch history (the
// userbot in production; injectable for the e2e harness, whose fake server
// answers getHistory on any context).
func RunWatchCatchUp(botCtx *ext.Context, fetchResolve func() *ext.Context) {
	if fetchResolve == nil {
		return
	}
	uctx := fetchResolve()
	if uctx == nil {
		return
	}
	logger := log.FromContext(uctx)
	watches, err := database.ListAllWatchChats(uctx)
	if err != nil {
		logger.Errorf("Watch catch-up: failed to list watches: %v", err)
		return
	}
	if len(watches) == 0 {
		return
	}
	logger.Infof("Watch catch-up: starting for %d watch(es)", len(watches))
	bootStart := time.Now()
	// Rotate the start index per boot-hour: ListAllWatchChats order is
	// DB-dependent but stable, so without rotation a head watch with a
	// sustained full backlog would consume the whole budget every boot and
	// starve the watches behind it.
	offset := int(time.Now().Unix()/3600) % len(watches)
	enqueuedTotal := int64(0)
	// Watches whose chat never resolved to a peer cannot be backfilled; the
	// owner hears about it once per boot instead of only a log line.
	missingByUser := make(map[uint][]int64)
	for i := 0; i < len(watches); i++ {
		watch := watches[(i+offset)%len(watches)]
		if enqueuedTotal >= watchCatchUpBootFileCap || time.Since(bootStart) >= watchCatchUpBootWallCap {
			// Boot-run budget spent: watches not yet visited keep their
			// cursors and are picked up on the next boot.
			logger.Warnf("Watch catch-up: boot budget reached (%d files resolved (enqueued or dedup-skipped), %s elapsed); %d watch(es) deferred to the next boot",
				enqueuedTotal, time.Since(bootStart).Round(time.Second), len(watches)-i)
			break
		}
		enqueued, peerMissing := runWatchCatchUpOne(botCtx, uctx, watch)
		enqueuedTotal += int64(enqueued)
		if peerMissing {
			missingByUser[watch.UserID] = append(missingByUser[watch.UserID], watch.ChatID)
		}
		// Pace the sequential watch loop: at least 1s between getHistory
		// RPCs across watches.
		time.Sleep(watchCatchUpPacing)
	}
	sendWatchCatchUpNoPeer(botCtx, uctx, missingByUser)
	logger.Info("Watch catch-up: finished")
}

// runWatchCatchUpOne backfills one watch and returns how many files it
// durably resolved (enqueued or dedup-skipped): the boot budget counts
// resolved intake volume, not just task creation, so a run of pure
// dedup-skips still consumes budget honestly. peerMissing reports a watch it
// could not start at all because the chat has no cached peer.
func runWatchCatchUpOne(botCtx *ext.Context, uctx *ext.Context, watch *database.WatchChat) (enqueued int, peerMissing bool) {
	counters := &watchCatchUpCounters{}
	defer func() { enqueued = counters.enqueueCount() }()
	// Claims deduplicate live vs backfill intake; clear this watch's claims
	// when the run ends so memory stays bounded (catch-up runs once per boot).
	defer watchLiveSeenSet.reset(watch.ID)
	logger := log.FromContext(uctx)
	peer := telegram.ResolveInputPeer(uctx, watch.ChatID)
	if peer == nil {
		logger.Warnf("Watch catch-up: no peer for chat %d, skipping watch %d", watch.ChatID, watch.ID)
		return 0, true
	}
	cursor := int64(0)
	if watch.LastMessageID != nil {
		cursor = *watch.LastMessageID
	}
	// First boot for this watch: record the current newest message as the
	// cursor and backfill nothing (guarded write — never lowers).
	if cursor == 0 {
		newest, err := fetchNewestMessageID(uctx, peer)
		if err != nil {
			logger.Warnf("Watch catch-up: failed to initialize cursor for chat %d: %v", watch.ChatID, err)
			return
		}
		if newest == 0 {
			// Empty chat: leave the cursor unset; the first live event
			// initializes it.
			return
		}
		if err := database.TouchWatchCursor(uctx, watch.ID, newest); err != nil {
			logger.Warnf("Watch catch-up: failed to store init cursor for chat %d: %v", watch.ChatID, err)
		} else {
			logger.Infof("Watch catch-up: cursor initialized to %d for chat %d (no backfill)", newest, watch.ChatID)
		}
		return
	}

	// The whole per-watch run shares one wall-clock budget: aborting
	// cleanly is always safe, because the cursor only advances on durable
	// enqueue — a budget abort simply leaves the rest for the next boot.
	ctx, cancel := context.WithTimeout(uctx, watchCatchUpBudget)
	defer cancel()

	fetch := func(offsetID int) ([]*tg.Message, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if offsetID != int(cursor) {
			time.Sleep(watchCatchUpPacing)
		}
		return fetchHistoryPage(ctx, uctx, peer, offsetID)
	}

	msgs, capped, err := planWatchCatchUpPages(fetch, int(cursor), watchCatchUpCap)
	if err != nil && len(msgs) == 0 {
		logger.Warnf("Watch catch-up: fetch failed for chat %d: %v", watch.ChatID, err)
		return
	}
	if err != nil {
		// Budget abort or mid-run fetch error: process what was collected,
		// then flush and summarize — the rest re-fetches next boot.
		logger.Warnf("Watch catch-up: aborted for chat %d after %d messages: %v", watch.ChatID, len(msgs), err)
	}

	fetched := 0
	// groupFilesFed / maxSeenID feed the post-flush cursor advance below.
	var groupFilesFed, maxSeenID int64
	for _, msg := range msgs {
		if int64(msg.ID) > maxSeenID {
			maxSeenID = int64(msg.ID)
		}
		media, ok := msg.GetMedia()
		if !ok || media == nil {
			continue
		}
		switch media.(type) {
		case *tg.MessageMediaDocument, *tg.MessageMediaPhoto:
		default:
			continue
		}
		// The shared intake below claims this message ID, so a message the
		// live path already observed is dropped there; unrelated older
		// backlog is never dropped, even when a live post has advanced the
		// cursor far ahead (the cursor is a high-water mark, not a filter).
		file, err := tfile.FromMediaMessage(media, uctx.Raw, msg, tfile.WithNameIfEmpty(tgutil.GenFileNameFromMessage(*msg)))
		if err != nil {
			logger.Warnf("Watch catch-up: failed to build file from message %d in chat %d: %v", msg.ID, watch.ChatID, err)
			continue
		}
		// A live-claimed message will be dropped by the intake; do not count
		// it as backfill work (the counter gates the cursor advance and the
		// summary). The check is advisory: if the live path claims the ID in
		// the meantime, the intake still deduplicates it.
		alreadyLive := watchLiveSeenSet.held(watch.ID, int64(msg.ID))
		if gid, grouped := msg.GetGroupedID(); grouped && gid != 0 && !alreadyLive {
			groupFilesFed++
		}
		if !alreadyLive {
			fetched++
		}
		processMediaEventForWatch(botCtx, userclient.MediaMessageEvent{
			Ctx:       uctx,
			ChatID:    watch.ChatID,
			MessageID: msg.ID,
			File:      file,
		}, watch, watchIntakeOpts{
			live:        false,
			strategyPin: tcbdata.ConflictStrategyRename,
			counters:    counters,
		})
	}

	// Force-flush the album buffer BEFORE the summary: a straddled album
	// must not wait for a live event that may never come, and the summary's
	// enqueue counts must include the flushed albums.
	watchMediaGroupMgr.FlushChat(watch.ChatID)

	// Advance the cursor over messages that were evaluated and produced no
	// durable task (filtered-out types, regex rejects, plain text) — the
	// same observation-counts semantics the live path applies. Without
	// this, a ≥500 block of non-matching messages re-fetches on every boot
	// forever. Only safe when EVERY fed message resolved on its path: every
	// fed single enqueued or dedup-skipped, and every fed album file
	// flushed, filtered or skipped. A failed task/flush must stay
	// re-fetchable, and single/album IDs interleave, so any unresolved
	// message blocks the whole advance (conservative, still progress-safe:
	// failures are transient and logged).
	if maxSeenID > 0 && counters.singlesFed.Load() == counters.singles.Load() && counters.albumResolved.Load() == groupFilesFed {
		_ = advanceWatchCursor(uctx, watch.ID, maxSeenID)
	}

	if fetched == 0 {
		// Silent when nothing new — no summary noise on quiet restarts.
		return
	}
	sendWatchCatchUpSummary(botCtx, uctx, watch, fetched, counters.enqueueCount(), int(counters.albumTasks.Load()), capped)
	return
}

// fetchNewestMessageID returns the newest message ID of a chat (0 when the
// chat has no messages) — the guarded first-boot cursor init. The canonical
// newest call anchors at the top: OffsetID 0, no AddOffset shift.
func fetchNewestMessageID(ctx *ext.Context, peer tg.InputPeerClass) (int64, error) {
	res, err := ctx.Raw.MessagesGetHistory(ctx, &tg.MessagesGetHistoryRequest{
		Peer:  peer,
		Limit: 1,
	})
	if err != nil {
		return 0, err
	}
	logger := log.FromContext(ctx)
	var classes []tg.MessageClass
	switch m := res.(type) {
	case *tg.MessagesMessages:
		classes = m.Messages
	case *tg.MessagesMessagesSlice:
		classes = m.Messages
	case *tg.MessagesChannelMessages:
		classes = m.Messages
	case *tg.MessagesMessagesNotModified:
		logger.Debug("Watch catch-up: newest fetch returned NotModified")
		return 0, nil
	default:
		logger.Debugf("Watch catch-up: newest fetch returned %T", res)
		return 0, nil
	}
	for _, class := range classes {
		if msg, ok := class.(*tg.Message); ok && msg != nil {
			return int64(msg.ID), nil
		}
	}
	logger.Debugf("Watch catch-up: newest fetch returned %d classes, no *tg.Message", len(classes))
	return 0, nil
}

// fetchHistoryPage fetches one page of history strictly above the anchor.
// Telegram's offset window (core.telegram.org/api/offsets): positions count
// from the newest, offset = pos(offsetID) + addOffset, and the response is
// the `limit` messages at positions (offset, offset+limit]. The anchor
// message itself rides in the window when addOffset == -limit, and MinID is
// applied AFTER slicing — a page fetched with AddOffset:-limit + MinID
// comes back one message short, which planPagesWithSize would read as
// "caught up" (the walk stalls after one page). AddOffset:-(limit+1)
// excludes the anchor, so a full page is exactly pageSize NEW messages and
// a short page really means "fewer than pageSize+1 newer messages exist".
// No MinID: the client-side `msg.ID <= cursor` filter in planPagesWithSize
// does that job without breaking full-page detection.
func fetchHistoryPage(ctx context.Context, ectx *ext.Context, peer tg.InputPeerClass, offsetID int) ([]*tg.Message, error) {
	res, err := ectx.Raw.MessagesGetHistory(ctx, &tg.MessagesGetHistoryRequest{
		Peer:      peer,
		OffsetID:  offsetID,
		AddOffset: -(watchCatchUpPageSize + 1),
		Limit:     watchCatchUpPageSize,
	})
	if err != nil {
		return nil, err
	}
	var classes []tg.MessageClass
	switch m := res.(type) {
	case *tg.MessagesMessages:
		classes = m.Messages
	case *tg.MessagesMessagesSlice:
		classes = m.Messages
	case *tg.MessagesChannelMessages:
		classes = m.Messages
	case *tg.MessagesMessagesNotModified:
		return nil, nil
	}
	msgs := make([]*tg.Message, 0, len(classes))
	for _, class := range classes {
		if msg, ok := class.(*tg.Message); ok && msg != nil {
			msgs = append(msgs, msg)
		}
	}
	log.FromContext(ctx).Debug("Watch catch-up: history page", "offset_id", offsetID, "response", fmt.Sprintf("%T", res), "count", len(msgs))
	return msgs, nil
}

// sendWatchCatchUpSummary reports one watch's backfill result to its owner
// after the album flush. Wording says "enqueued": enqueue is the durability
// boundary — a task that later fails terminally is surfaced by the watch
// notification, not re-fetched. The message goes through a per-call copy of
// the bot context: an ext context keeps a message-ID random source that is
// not safe for concurrent use, and this runs beside the live listener.
func sendWatchCatchUpSummary(botCtx *ext.Context, uctx *ext.Context, watch *database.WatchChat, fetched, enqueued, albums int, capped bool) {
	logger := log.FromContext(uctx)
	user, err := database.GetUserByID(uctx, watch.UserID)
	if err != nil {
		logger.Errorf("Watch catch-up: failed to get user %d for summary: %v", watch.UserID, err)
		return
	}
	if err := sendWatchCatchUpMessage(botCtx, uctx, user.ChatID, i18nk.BotMsgWatchCatchupSummary, map[string]any{
		"Chat":     watch.ChatID,
		"Fetched":  fetched,
		"Enqueued": enqueued,
		"Albums":   albums,
		"Capped":   capped,
		"Cap":      watchCatchUpCap,
	}); err != nil {
		logger.Errorf("Watch catch-up: failed to send summary to user %d: %s", user.ChatID, err)
	}
}

// sendWatchCatchUpNoPeer tells each owner which watched chats could not be
// backfilled for lack of a cached peer: the run did not advance their cursor,
// so the notice names the recovery step instead of leaving only a log line.
func sendWatchCatchUpNoPeer(botCtx *ext.Context, uctx *ext.Context, missingByUser map[uint][]int64) {
	logger := log.FromContext(uctx)
	for userID, chats := range missingByUser {
		user, err := database.GetUserByID(uctx, userID)
		if err != nil {
			logger.Errorf("Watch catch-up: failed to get user %d for the peer notice: %v", userID, err)
			continue
		}
		ids := make([]string, 0, len(chats))
		for _, chatID := range chats {
			ids = append(ids, strconv.FormatInt(chatID, 10))
		}
		if err := sendWatchCatchUpMessage(botCtx, uctx, user.ChatID, i18nk.BotMsgWatchCatchupSkippedNoPeer, map[string]any{
			"Count": len(chats),
			"Chats": strings.Join(ids, ", "),
		}); err != nil {
			logger.Errorf("Watch catch-up: failed to send the peer notice to user %d: %s", user.ChatID, err)
		}
	}
}

// sendWatchCatchUpMessage renders key with data and sends it to one private
// chat through a per-call copy of the bot context: an ext context keeps a
// message-ID random source that is not safe to share with the live listener.
func sendWatchCatchUpMessage(botCtx *ext.Context, uctx *ext.Context, userChatID int64, key i18nk.Key, data map[string]any) error {
	text, entities, err := tgutil.RenderHTML(i18n.T(key, tgutil.EscapeHTMLTemplateData(data)))
	if err != nil {
		return fmt.Errorf("render %s: %w", key, err)
	}
	sendCtx := newBotContext(uctx, botCtx)
	if _, err := sendCtx.SendMessage(userChatID, &tg.MessagesSendMessageRequest{
		Message:  text,
		Entities: entities,
	}); err != nil {
		return fmt.Errorf("send %s: %w", key, err)
	}
	return nil
}
