package handlers

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gotd/td/tg"
	userclient "github.com/krau/SaveAny-Bot/client/user"
	"github.com/krau/SaveAny-Bot/common/i18n"
	"github.com/krau/SaveAny-Bot/common/i18n/i18nk"
	"github.com/krau/SaveAny-Bot/common/utils/tgutil"
	"github.com/krau/SaveAny-Bot/database"
	"github.com/krau/SaveAny-Bot/pkg/tfile"
	"github.com/krau/mygotg/ext"
)

// descending builds a getHistory-style batch: ids listed newest-first.
func descending(ids ...int) []*tg.Message {
	msgs := make([]*tg.Message, 0, len(ids))
	for _, id := range ids {
		msgs = append(msgs, &tg.Message{ID: id})
	}
	return msgs
}

// fakeHistory serves pages from a full DESCENDING id list, anchored like the
// real API: the page holds messages with id > offsetID (and id > minID),
// newest first, up to pageSize.
func fakeHistory(all []int, pageSize int, minID int, calls *int) historyFetchPage {
	return func(offsetID int) ([]*tg.Message, error) {
		*calls++
		if offsetID < 0 {
			offsetID = 0
		}
		boundary := offsetID
		if minID > boundary {
			boundary = minID
		}
		page := make([]int, 0, pageSize)
		for _, id := range all {
			if id <= boundary {
				continue
			}
			page = append(page, id)
			if len(page) == pageSize {
				break
			}
		}
		// reverse → descending (newest first)
		for i, j := 0, len(page)-1; i < j; i, j = i+1, j-1 {
			page[i], page[j] = page[j], page[i]
		}
		return descending(page...), nil
	}
}

func ids(msgs []*tg.Message) []int {
	out := make([]int, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, m.ID)
	}
	return out
}

func TestPlanWatchCatchUpPages(t *testing.T) {
	all := []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	t.Run("walks ascending from cursor to present", func(t *testing.T) {
		calls := 0
		fetch := fakeHistory(all, 4, 0, &calls)
		msgs, capped, err := planPagesWithSize(fetch, 3, 500, 4)
		if err != nil {
			t.Fatal(err)
		}
		if capped {
			t.Error("must not be capped")
		}
		if got := ids(msgs); fmt.Sprint(got) != "[4 5 6 7 8 9 10]" {
			t.Errorf("ids = %v, want ascending [4 5 6 7 8 9 10]", got)
		}
	})
	t.Run("gaps across page boundaries are kept", func(t *testing.T) {
		sparse := []int{1, 2, 5, 9, 20}
		calls := 0
		fetch := fakeHistory(sparse, 2, 0, &calls)
		msgs, capped, err := planPagesWithSize(fetch, 0, 500, 2)
		if err != nil {
			t.Fatal(err)
		}
		if capped || len(msgs) != len(sparse) {
			t.Fatalf("got %v capped=%v", ids(msgs), capped)
		}
	})
	t.Run("cap stops the walk", func(t *testing.T) {
		calls := 0
		fetch := fakeHistory(all, 3, 0, &calls)
		msgs, capped, err := planPagesWithSize(fetch, 0, 5, 3)
		if err != nil {
			t.Fatal(err)
		}
		if !capped {
			t.Error("cap hit must be reported")
		}
		if len(msgs) != 5 {
			t.Fatalf("len = %d, want 5", len(msgs))
		}
		if got := ids(msgs); fmt.Sprint(got) != "[1 2 3 4 5]" {
			t.Errorf("ids = %v, want the OLDEST five (backfill is forward)", got)
		}
	})
	t.Run("album split across pages stays contiguous", func(t *testing.T) {
		// Album 7,6,5 split: page 1 returns 10..6, page 2 returns 5..1.
		calls := 0
		fetch := fakeHistory(all, 5, 0, &calls)
		msgs, _, err := planPagesWithSize(fetch, 4, 500, 5)
		if err != nil {
			t.Fatal(err)
		}
		// cursor=4 → [5 6 7 8 9 10] ascending, album members adjacent
		if got := ids(msgs); fmt.Sprint(got) != "[5 6 7 8 9 10]" {
			t.Errorf("ids = %v", got)
		}
	})
	t.Run("straddled boundary: nothing at or below the cursor returns", func(t *testing.T) {
		calls := 0
		fetch := fakeHistory(all, 4, 0, &calls)
		msgs, _, err := planPagesWithSize(fetch, 10, 500, 4)
		if err != nil {
			t.Fatal(err)
		}
		if len(msgs) != 0 {
			t.Errorf("cursor at newest must fetch nothing, got %v", ids(msgs))
		}
	})
	t.Run("short batch ends the walk", func(t *testing.T) {
		calls := 0
		fetch := fakeHistory(all, 100, 0, &calls)
		_, _, err := planPagesWithSize(fetch, 0, 500, 100)
		if err != nil {
			t.Fatal(err)
		}
		if calls != 1 {
			t.Errorf("calls = %d, want 1 (single short batch)", calls)
		}
	})
	t.Run("fetch error surfaces with collected messages", func(t *testing.T) {
		calls := 0
		underlying := fakeHistory(all, 2, 0, &calls)
		fetch := func(offsetID int) ([]*tg.Message, error) {
			msgs, err := underlying(offsetID)
			if calls >= 2 {
				return nil, errors.New("boom")
			}
			return msgs, err
		}
		msgs, capped, err := planPagesWithSize(fetch, 0, 500, 2)
		if err == nil {
			t.Fatal("error must surface")
		}
		if capped {
			t.Error("an abort is not a cap")
		}
		if len(msgs) != 2 {
			t.Errorf("collected = %v, want the first page kept", ids(msgs))
		}
	})
	t.Run("budget abort is honored", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		calls := 0
		// A full first page forces a second fetch, which the aborted
		// budget rejects.
		underlying := fakeHistory(all, 2, 0, &calls)
		fetch := func(offsetID int) ([]*tg.Message, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if calls == 0 {
				cancel() // budget expires after the first page
			}
			return underlying(offsetID)
		}
		msgs, capped, err := planPagesWithSize(fetch, 0, 500, 2)
		if err == nil {
			t.Fatal("abort must surface")
		}
		if capped || len(msgs) == 0 {
			t.Errorf("collected before abort must be kept: %v capped=%v", ids(msgs), capped)
		}
	})
}

// The guarded first-boot init must never lower an existing cursor: the
// init write goes through the same TouchWatchCursor guard as every advance.
func TestTouchWatchCursorGuard(t *testing.T) {
	setupWatchDB(t)
	ctx := context.Background()
	user := database.User{ChatID: 1}
	if err := database.DB().Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	watch := database.WatchChat{UserID: user.ID, ChatID: 100}
	if err := database.DB().Create(&watch).Error; err != nil {
		t.Fatal(err)
	}
	if err := database.TouchWatchCursor(ctx, watch.ID, 500); err != nil {
		t.Fatal(err)
	}
	// A stale write (older message observed out of order, or a concurrent
	// init) must not lower the cursor.
	if err := database.TouchWatchCursor(ctx, watch.ID, 300); err != nil {
		t.Fatal(err)
	}
	got, err := database.GetWatchChatsByChatID(ctx, 100)
	if err != nil || len(got) != 1 {
		t.Fatalf("reload: %v", err)
	}
	if got[0].LastMessageID == nil || *got[0].LastMessageID != 500 {
		t.Fatalf("cursor = %v, want 500 (guarded, never lowered)", got[0].LastMessageID)
	}
	// The same ID is a no-op, not an error.
	if err := database.TouchWatchCursor(ctx, watch.ID, 500); err != nil {
		t.Fatal(err)
	}
}

// setupWatchDB provisions a temp config + SQLite database for cursor tests.
func setupWatchDB(t *testing.T) {
	t.Helper()
	// database.Init Fatalf's on an open failure, and the default ncruces
	// WASM driver cannot open absolute Windows paths (pre-existing upstream
	// defect) — run these tests with -tags sqlite_glebarez.
	path := filepath.Join(t.TempDir(), "watch_test.db")
	// Probe-open: database.Init Fatalf's on an open failure, and the
	// default ncruces WASM driver cannot open absolute Windows paths
	// (pre-existing upstream defect) — skip, not fail, on those platforms.
	if g, err := database.Open(path); err != nil {
		t.Skipf("sqlite driver cannot open a database on this platform; run with -tags sqlite_glebarez: %v", err)
	} else if sqlDB, dbErr := g.DB(); dbErr == nil {
		_ = sqlDB.Close()
	}
	database.Init(context.Background(), path)
	t.Cleanup(func() {
		_ = database.Close()
	})
}

// The album buffer must never hold the same message twice: the live
// listener and the catch-up backfill feed it concurrently, and a message
// duplicated inside ONE batch task bypasses every dedup layer (the ledger
// row only exists after the first copy uploads).
func TestWatchMediaGroupBufferDedupsMessageIDs(t *testing.T) {
	done := make(chan []tfile.TGFileMessage, 1)
	file := buildGroupFile(t, "", "dup.jpg", 42)
	watchMediaGroupMgr.addFile(1001, 7, file, 50*time.Millisecond, func(files []tfile.TGFileMessage) {
		done <- files
	}, false)
	// The same message re-fed by the overlapping catch-up path.
	watchMediaGroupMgr.addFile(1001, 7, file, 50*time.Millisecond, func(files []tfile.TGFileMessage) {
		t.Error("second registration must not restart or own the flush")
	}, false)
	select {
	case files := <-done:
		if len(files) != 1 {
			t.Fatalf("flushed %d files, want 1 (duplicate message rejected)", len(files))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("flush did not fire")
	}
	// A different message ID in the same chat still buffers and flushes.
	flushed := make(chan int, 1)
	watchMediaGroupMgr.addFile(1001, 7, groupFileWithID(t, "", "other.jpg", 42, 556), 50*time.Millisecond, func(files []tfile.TGFileMessage) {
		flushed <- len(files)
	}, false)
	watchMediaGroupMgr.FlushChat(1001)
	select {
	case n := <-flushed:
		if n != 1 {
			t.Fatalf("distinct message flushed %d files, want 1", n)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("FlushChat did not flush the distinct message")
	}
}

// groupFileWithID is buildGroupFile with an explicit message ID.
func groupFileWithID(t *testing.T, caption, fileName string, groupID, msgID int) tfile.TGFileMessage {
	t.Helper()
	doc := &tg.Document{
		ID:         1,
		Size:       10,
		MimeType:   "video/mp4",
		Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeFilename{FileName: fileName}},
	}
	msg := &tg.Message{Message: caption, ID: msgID}
	msg.Flags.Set(9)
	msg.Media = &tg.MessageMediaDocument{Document: doc}
	msg.SetGroupedID(int64(groupID))
	file, err := tfile.FromMediaMessage(msg.Media, nil, msg)
	if err != nil {
		t.Fatalf("FromMediaMessage: %v", err)
	}
	return file
}

// CurrentWatchCursor reads the durable cursor and distinguishes unset.
func TestCurrentWatchCursor(t *testing.T) {
	setupWatchDB(t)
	ctx := context.Background()
	user := database.User{ChatID: 1}
	if err := database.DB().Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	watch := database.WatchChat{UserID: user.ID, ChatID: 100}
	if err := database.DB().Create(&watch).Error; err != nil {
		t.Fatal(err)
	}
	if _, ok, err := database.CurrentWatchCursor(ctx, watch.ID); err != nil || ok {
		t.Fatalf("unset cursor: ok=%v err=%v, want false/nil", ok, err)
	}
	if err := database.TouchWatchCursor(ctx, watch.ID, 4242); err != nil {
		t.Fatal(err)
	}
	cur, ok, err := database.CurrentWatchCursor(ctx, watch.ID)
	if err != nil || !ok || cur != 4242 {
		t.Fatalf("cursor = %d ok=%v err=%v, want 4242/true/nil", cur, ok, err)
	}
}

// The live listener and the boot catch-up can interleave addFile calls on the
// same (chat, user) buffer; under -race the mutex must hold, and the flush
// must contain exactly one copy of every message ID.
func TestWatchMediaGroupBufferInterleavedWriters(t *testing.T) {
	const n = 50
	files := make([]tfile.TGFileMessage, 0, n)
	for i := 1; i <= n; i++ {
		files = append(files, groupFileWithID(t, "", fmt.Sprintf("f%d.jpg", i), 42, 2000+i))
	}
	flushed := make(chan int, 1)
	register := func(f tfile.TGFileMessage) {
		watchMediaGroupMgr.addFile(2002, 8, f, time.Hour, func(got []tfile.TGFileMessage) {
			flushed <- len(got)
		}, false)
	}
	var wg sync.WaitGroup
	for g := 0; g < 2; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, f := range files {
				register(f)
			}
		}()
	}
	wg.Wait()
	watchMediaGroupMgr.FlushChat(2002)
	select {
	case got := <-flushed:
		if got != n {
			t.Fatalf("flushed %d files, want %d (one copy per message under interleave)", got, n)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("FlushChat did not flush the interleaved buffer")
	}
}

// Live intake advances the cursor only on RESOLVED events. A deterministic
// skip counts as resolved — here the user has no default storage, so
// nothing is ever enqueued, yet the cursor must move (busy-channel
// correctness). The same event re-fed as backfill must NOT move it:
// backfill advances only after a durable enqueue.
func TestWatchIntakeLiveCursorAdvancesOnResolvedSkip(t *testing.T) {
	setupWatchDB(t)
	ctx := context.Background()
	user := database.User{ChatID: 1}
	if err := database.DB().Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	watch := database.WatchChat{UserID: user.ID, ChatID: 100}
	if err := database.DB().Create(&watch).Error; err != nil {
		t.Fatal(err)
	}
	botCtx := ext.NewContext(ctx, nil, nil, nil, nil, nil, false)
	event := userclient.MediaMessageEvent{
		Ctx:       botCtx,
		ChatID:    100,
		MessageID: 777,
		File:      groupFileWithID(t, "", "intake.jpg", 0, 777),
	}
	processMediaEventForWatch(botCtx, event, &watch, watchIntakeOpts{live: true})
	cur, ok, err := database.CurrentWatchCursor(ctx, watch.ID)
	if err != nil || !ok || cur != 777 {
		t.Fatalf("cursor = %d ok=%v err=%v, want 777/true/nil (deterministic skip resolves)", cur, ok, err)
	}
	event.MessageID = 778
	event.File = groupFileWithID(t, "", "intake2.jpg", 0, 778)
	processMediaEventForWatch(botCtx, event, &watch, watchIntakeOpts{live: false})
	cur, _, err = database.CurrentWatchCursor(ctx, watch.ID)
	if err != nil || cur != 777 {
		t.Fatalf("cursor = %d err=%v, want 777 (backfill advances only on durable enqueue)", cur, err)
	}
}

func TestWatchLiveSeenClaimsAreExact(t *testing.T) {
	const watchID = 99
	watchLiveSeenSet.reset(watchID)
	t.Cleanup(func() { watchLiveSeenSet.reset(watchID) })

	if !watchLiveSeenSet.claim(watchID, 800) {
		t.Fatal("first claim rejected")
	}
	if watchLiveSeenSet.claim(watchID, 800) {
		t.Fatal("duplicate claim accepted")
	}
	if watchLiveSeenSet.claim(watchID, 700) != true {
		t.Fatal("unrelated older message must be claimable")
	}
	watchLiveSeenSet.reset(watchID)
	if !watchLiveSeenSet.claim(watchID, 800) {
		t.Fatal("claim after reset rejected")
	}
}

// TestBackfillBelowLiveCursorIsNotSkipped is the regression for the catch-up
// data loss: when a live post has advanced the cursor past an older backlog
// message, backfill must still process that message (exact claim), not compare
// it against the live high-water mark.
func TestBackfillBelowLiveCursorIsNotSkipped(t *testing.T) {
	setupWatchDB(t)
	ctx := context.Background()
	user := database.User{ChatID: 1}
	if err := database.DB().Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	watch := database.WatchChat{UserID: user.ID, ChatID: 100}
	if err := database.DB().Create(&watch).Error; err != nil {
		t.Fatal(err)
	}
	// Simulate one live message in a busy chat advancing the cursor to 900.
	if err := database.TouchWatchCursor(ctx, watch.ID, 900); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { watchLiveSeenSet.reset(watch.ID) })

	botCtx := ext.NewContext(ctx, nil, nil, nil, nil, nil, false)
	event := userclient.MediaMessageEvent{
		Ctx:       botCtx,
		ChatID:    100,
		MessageID: 800,
		File:      groupFileWithID(t, "", "backlog.jpg", 0, 800),
	}
	processMediaEventForWatch(botCtx, event, &watch, watchIntakeOpts{live: false})
	if !watchLiveSeenSet.held(watch.ID, 800) {
		t.Fatal("backfill message below the live cursor was skipped; the offline backlog would be lost")
	}
}

// TestFlushChatOnlyFlushesCatchUpBuffers proves the boot catch-up cannot split
// a live album: force-flushing is limited to buffers that received backfill
// members, while a purely live buffer keeps its own timer.
func TestFlushChatOnlyFlushesCatchUpBuffers(t *testing.T) {
	const userID = 4242
	liveChat, backfillChat, mixedChat := int64(99001), int64(99002), int64(99003)
	t.Cleanup(func() {
		for _, chatID := range []int64{liveChat, backfillChat, mixedChat} {
			watchMediaGroupMgr.take(chatID, userID)
		}
	})

	liveCalls, backfillCalls, mixedCalls := 0, 0, 0
	watchMediaGroupMgr.addFile(liveChat, userID, groupFileWithID(t, "", "live.jpg", 0, 1), time.Hour,
		func([]tfile.TGFileMessage) { liveCalls++ }, true)
	watchMediaGroupMgr.addFile(backfillChat, userID, groupFileWithID(t, "", "backfill.jpg", 0, 2), time.Hour,
		func([]tfile.TGFileMessage) { backfillCalls++ }, false)
	watchMediaGroupMgr.addFile(mixedChat, userID, groupFileWithID(t, "", "m1.jpg", 0, 3), time.Hour,
		func([]tfile.TGFileMessage) { mixedCalls++ }, true)
	watchMediaGroupMgr.addFile(mixedChat, userID, groupFileWithID(t, "", "m2.jpg", 0, 4), time.Hour,
		func([]tfile.TGFileMessage) { mixedCalls++ }, false)

	watchMediaGroupMgr.FlushChat(liveChat)
	if liveCalls != 0 {
		t.Fatalf("FlushChat flushed a live-only buffer %d time(s); an in-flight live album would be split", liveCalls)
	}
	watchMediaGroupMgr.FlushChat(backfillChat)
	if backfillCalls != 1 {
		t.Fatalf("FlushChat backfill calls = %d, want 1", backfillCalls)
	}
	watchMediaGroupMgr.FlushChat(mixedChat)
	if mixedCalls != 1 {
		t.Fatalf("FlushChat mixed-buffer calls = %d, want 1 (a backfill member must force the flush)", mixedCalls)
	}
}

// The no-peer notice must say what happened and how to unblock the backfill:
// a skipped watch is otherwise silent, which is exactly the failure mode this
// key exists to fix.
func TestWatchCatchUpNoPeerNotice(t *testing.T) {
	for _, tc := range []struct {
		lang string
		want []string
	}{
		{lang: "en", want: []string{"2 watched chat(s)", "-1001, -1002", "Sync peers"}},
		{lang: "zh-Hans", want: []string{"2 个已监听聊天", "-1001, -1002", "同步对话"}},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			i18n.Init(tc.lang)
			text, entities, err := tgutil.RenderHTML(i18n.T(i18nk.BotMsgWatchCatchupSkippedNoPeer, tgutil.EscapeHTMLTemplateData(map[string]any{
				"Count": 2,
				"Chats": "-1001, -1002",
			})))
			if err != nil {
				t.Fatalf("render: %v", err)
			}
			if len(entities) == 0 {
				t.Fatal("notice lost its formatting entities")
			}
			for _, want := range tc.want {
				if !strings.Contains(text, want) {
					t.Fatalf("notice %q does not contain %q", text, want)
				}
			}
		})
	}
	i18n.Init("")
}
