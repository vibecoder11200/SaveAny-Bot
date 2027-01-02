package handlers

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/message"
	"github.com/gotd/td/tg"
	"github.com/krau/SaveAny-Bot/common/i18n"
	"github.com/krau/SaveAny-Bot/common/i18n/i18nk"
	"github.com/krau/SaveAny-Bot/common/utils/fsutil"
	"github.com/krau/SaveAny-Bot/config"
	"github.com/krau/SaveAny-Bot/database"
	"github.com/krau/mygotg/dispatcher"
	"github.com/krau/mygotg/ext"
	tgstorage "github.com/krau/mygotg/storage"
	"github.com/krau/mygotg/types"
)

// cmdFixture records the text of the last reply a handler sent.
type cmdFixture struct {
	ctx  *ext.Context
	sent *tg.MessagesSendMessageRequest
}

func (f *cmdFixture) text() string {
	if f.sent == nil {
		return ""
	}
	return f.sent.Message
}

func newCmdFixture(t *testing.T, chatID int64) *cmdFixture {
	t.Helper()
	fixture := new(cmdFixture)
	peer := &tg.PeerUser{UserID: chatID}
	peers := tgstorage.NewPeerStorage(nil, true)
	peers.AddPeer(chatID, 1, tgstorage.TypeUser, "")
	entities := &tg.Entities{Users: map[int64]*tg.User{chatID: {ID: chatID, AccessHash: 1}}}
	raw := tg.NewClient(telegram.InvokeFunc(func(_ context.Context, input bin.Encoder, output bin.Decoder) error {
		if err := input.Encode(new(bin.Buffer)); err != nil {
			return fmt.Errorf("encode %T: %w", input, err)
		}
		switch req := input.(type) {
		case *tg.MessagesSendMessageRequest:
			fixture.sent = req
			output.(*tg.UpdatesBox).Updates = &tg.UpdateShortSentMessage{ID: 2}
		default:
			return fmt.Errorf("unexpected request %T", input)
		}
		return nil
	}))
	fixture.ctx = ext.NewContext(t.Context(), raw, peers, nil, message.NewSender(raw), entities, false)
	_ = peer
	return fixture
}

func (f *cmdFixture) update(chatID int64, text string) *ext.Update {
	peer := &tg.PeerUser{UserID: chatID}
	msg := &tg.Message{ID: 1, PeerID: peer, Message: text}
	msg.SetFromID(peer)
	return &ext.Update{
		UpdateClass:      &tg.UpdateNewMessage{Message: msg},
		EffectiveMessage: types.ConstructMessage(msg),
		Entities:         f.ctx.Entities,
	}
}

// withCommandDB opens a database containing one user and installs a config with
// that user whitelisted and designated owner.
func withCommandDB(t *testing.T, chatID int64) *database.User {
	t.Helper()
	original := config.C()
	t.Cleanup(func() { config.Set(original) })
	database.Init(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := database.CreateUser(t.Context(), chatID); err != nil {
		t.Fatal(err)
	}
	user, err := database.GetUserByChatID(t.Context(), chatID)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.C()
	cfg.Users = []config.UserConfig{{ID: chatID, Enabled: true, DefaultStorageID: user.DefaultStorageID}}
	cfg.Web.OwnerChatID = chatID
	config.Set(cfg)
	return user
}

func setUserbot(enabled bool) {
	cfg := config.C()
	cfg.Telegram.Userbot.Enable = enabled
	config.Set(cfg)
}

func TestParserCmdEndsGroupAfterHelp(t *testing.T) {
	const chatID = 2001
	withCommandDB(t, chatID)
	fixture := newCmdFixture(t, chatID)
	want := i18n.T(i18nk.BotMsgParserHelpText)
	for _, text := range []string{"/parser", "/parser bogus"} {
		fixture.sent = nil
		if err := handleParserCmd(fixture.ctx, fixture.update(chatID, text)); err != dispatcher.EndGroups {
			t.Fatalf("%q returned %v, want EndGroups", text, err)
		}
		if fixture.text() != want {
			t.Fatalf("%q reply = %q, want the parser help", text, fixture.text())
		}
	}
}

func TestPurgeAcceptsQuotedStorageName(t *testing.T) {
	const chatID = 2002
	withCommandDB(t, chatID)
	fixture := newCmdFixture(t, chatID)
	if err := handlePurgeCmd(fixture.ctx, fixture.update(chatID, `/purge "My Storage"`)); err != dispatcher.EndGroups {
		t.Fatalf("handlePurgeCmd returned %v", err)
	}
	usage := i18n.T(i18nk.BotMsgPurgeUsage)
	if fixture.text() == usage {
		t.Fatal(`quoted storage name was rejected as a usage error`)
	}
	// The quoted name reaches the storage lookup, which fails because no such
	// storage exists for the user.
	wantNotFound := i18n.T(i18nk.BotMsgPurgeErrorNotFound, map[string]any{"Storage": "My Storage"})
	if fixture.text() != wantNotFound {
		t.Fatalf(`reply = %q, want the storage-not-found message`, fixture.text())
	}

	fixture.sent = nil
	if err := handlePurgeCmd(fixture.ctx, fixture.update(chatID, "/purge")); err != dispatcher.EndGroups {
		t.Fatalf("handlePurgeCmd returned %v", err)
	}
	if fixture.text() != usage {
		t.Fatalf("bare /purge reply = %q, want the usage message", fixture.text())
	}
}

func TestWatchRefusesWithoutUserbot(t *testing.T) {
	const chatID = 2003
	withCommandDB(t, chatID)
	setUserbot(false)
	fixture := newCmdFixture(t, chatID)
	if err := handleWatchCmd(fixture.ctx, fixture.update(chatID, "/watch @somechannel")); err != dispatcher.EndGroups {
		t.Fatalf("handleWatchCmd returned %v", err)
	}
	want := i18n.T(i18nk.BotMsgWatchErrorUserbotRequired)
	if fixture.text() != want {
		t.Fatalf("reply = %q, want the userbot-required message", fixture.text())
	}
	watches, err := database.CountWatchChats(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if watches != 0 {
		t.Fatalf("watches = %d, want none persisted", watches)
	}
}

func TestWatchRequiresDefaultStorageOnlyWithoutOverride(t *testing.T) {
	const chatID = 2004
	withCommandDB(t, chatID)
	setUserbot(true)
	fixture := newCmdFixture(t, chatID)
	defaultMissing := i18n.T(i18nk.BotMsgCommonErrorDefaultStorageNotSet)

	// Without an override the missing default storage is still an error.
	if err := handleWatchCmd(fixture.ctx, fixture.update(chatID, "/watch @somechannel")); err != dispatcher.EndGroups {
		t.Fatalf("handleWatchCmd returned %v", err)
	}
	if fixture.text() != defaultMissing {
		t.Fatalf("reply = %q, want the default-storage message", fixture.text())
	}

	// With an explicit destination the default storage is irrelevant; the
	// command reaches storage resolution, which fails on the unknown name.
	fixture.sent = nil
	if err := handleWatchCmd(fixture.ctx, fixture.update(chatID, "/watch @somechannel storage:elsewhere")); err != dispatcher.EndGroups {
		t.Fatalf("handleWatchCmd returned %v", err)
	}
	if fixture.text() == defaultMissing {
		t.Fatal("storage: override was rejected for a missing default storage")
	}
	// The command proceeds to chat resolution, which this fixture cannot
	// serve; the point is that the destination override was accepted.
	if fixture.sent == nil {
		t.Fatal("no reply was sent")
	}
}

func TestMergeFinishedTaskRecordsKeepsBothStatuses(t *testing.T) {
	now := time.Now()
	failed := []database.TaskRecord{
		{TaskID: "f1", Status: "failed", CreatedAt: now.Add(-5 * time.Minute)},
		{TaskID: "f2", Status: "failed", CreatedAt: now.Add(-4 * time.Minute)},
		{TaskID: "f3", Status: "failed", CreatedAt: now.Add(-3 * time.Minute)},
	}
	partial := []database.TaskRecord{
		{TaskID: "p1", Status: "partial", CreatedAt: now.Add(-2 * time.Minute)},
		{TaskID: "p2", Status: "partial", CreatedAt: now.Add(-1 * time.Minute)},
	}
	merged := mergeFinishedTaskRecords(failed, partial, 3)
	ids := make([]string, 0, len(merged))
	for _, record := range merged {
		ids = append(ids, record.TaskID)
	}
	if got, want := strings.Join(ids, ","), "p2,p1,f3"; got != want {
		t.Fatalf("merged ids = %s, want %s", got, want)
	}
}

func TestImportRulePresetsIsIdempotent(t *testing.T) {
	const chatID = 2005
	user := withCommandDB(t, chatID)
	fixture := newCmdFixture(t, chatID)
	_ = fixture

	imported, skipped, err := importRulePresets(t.Context(), user.ID, 1, "media")
	if err != nil {
		t.Fatalf("first import: %v", err)
	}
	if imported != 5 || skipped != 0 {
		t.Fatalf("first import = %d imported, %d skipped; want 5/0", imported, skipped)
	}
	imported, skipped, err = importRulePresets(t.Context(), user.ID, 1, "media")
	if err != nil {
		t.Fatalf("second import: %v", err)
	}
	if imported != 0 || skipped != 5 {
		t.Fatalf("second import = %d imported, %d skipped; want 0/5", imported, skipped)
	}
	rules, err := database.GetRulesByUserID(t.Context(), user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 5 {
		t.Fatalf("rules = %d, want 5 stored presets", len(rules))
	}
}

func TestDirSizeByKindSeparatesResumeSidecars(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, size int) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("video.part", 100)
	write("video.bitmap", 20)
	write("video.mp4", 7)

	summary, err := fsutil.DirSizeByKind(dir)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Total != 127 {
		t.Fatalf("Total = %d, want 127", summary.Total)
	}
	if summary.Resume != 120 {
		t.Fatalf("Resume = %d, want 120", summary.Resume)
	}
}
