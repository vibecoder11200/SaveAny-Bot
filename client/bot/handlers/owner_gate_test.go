package handlers

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/message"
	"github.com/gotd/td/tg"
	"github.com/krau/SaveAny-Bot/common/i18n"
	"github.com/krau/SaveAny-Bot/common/i18n/i18nk"
	"github.com/krau/SaveAny-Bot/config"
	"github.com/krau/SaveAny-Bot/database"
	"github.com/krau/mygotg/ext"
	tgstorage "github.com/krau/mygotg/storage"
	"github.com/krau/mygotg/types"
)

const (
	testOwnerChatID = 42
	testOtherChatID = 43
)

// ownerTestFixture builds a bot context that records the outbound calls an
// owner gate can make: a reply message or a callback alert.
type ownerTestFixture struct {
	ctx     *ext.Context
	sent    *tg.MessagesSendMessageRequest
	alerted *tg.MessagesSetBotCallbackAnswerRequest
}

func newOwnerTestFixture(t *testing.T) *ownerTestFixture {
	t.Helper()
	fixture := new(ownerTestFixture)
	peers := tgstorage.NewPeerStorage(nil, true)
	peers.AddPeer(testOwnerChatID, 1, tgstorage.TypeUser, "")
	peers.AddPeer(testOtherChatID, 1, tgstorage.TypeUser, "")
	entities := &tg.Entities{Users: map[int64]*tg.User{
		testOwnerChatID: {ID: testOwnerChatID, AccessHash: 1},
		testOtherChatID: {ID: testOtherChatID, AccessHash: 1},
	}}
	raw := tg.NewClient(telegram.InvokeFunc(func(_ context.Context, input bin.Encoder, output bin.Decoder) error {
		if err := input.Encode(new(bin.Buffer)); err != nil {
			return fmt.Errorf("encode %T: %w", input, err)
		}
		switch req := input.(type) {
		case *tg.MessagesSendMessageRequest:
			fixture.sent = req
			output.(*tg.UpdatesBox).Updates = &tg.UpdateShortSentMessage{ID: 2}
		case *tg.MessagesSetBotCallbackAnswerRequest:
			fixture.alerted = req
			output.(*tg.BoolBox).Bool = &tg.BoolTrue{}
		default:
			return fmt.Errorf("unexpected request %T", input)
		}
		return nil
	}))
	fixture.ctx = ext.NewContext(t.Context(), raw, peers, nil, message.NewSender(raw), entities, false)
	return fixture
}

func (f *ownerTestFixture) messageUpdate(chatID int64) *ext.Update {
	peer := &tg.PeerUser{UserID: chatID}
	msg := &tg.Message{ID: 1, PeerID: peer, Message: "/update"}
	msg.SetFromID(peer)
	return &ext.Update{
		UpdateClass:      &tg.UpdateNewMessage{Message: msg},
		EffectiveMessage: types.ConstructMessage(msg),
		Entities:         f.ctx.Entities,
	}
}

// withOwnerConfig installs a whitelist and an optional explicit owner for the
// test and restores the global config snapshot afterwards.
func withOwnerConfig(t *testing.T, ownerChatID int64, whitelist ...int64) {
	t.Helper()
	original := config.C()
	t.Cleanup(func() { config.Set(original) })
	database.Init(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Error(err)
		}
	})
	cfg := config.C()
	cfg.Users = nil
	for _, id := range whitelist {
		cfg.Users = append(cfg.Users, config.UserConfig{ID: id, Enabled: true})
	}
	cfg.Web.OwnerChatID = ownerChatID
	config.Set(cfg)
}

func TestRequireOwnerAllowsOwner(t *testing.T) {
	withOwnerConfig(t, testOwnerChatID, testOwnerChatID, testOtherChatID)
	fixture := newOwnerTestFixture(t)
	if !requireOwner(fixture.ctx, fixture.messageUpdate(testOwnerChatID)) {
		t.Fatal("requireOwner(owner) = false, want true")
	}
	if fixture.sent != nil {
		t.Fatalf("owner was refused with %+v", fixture.sent.Message)
	}
}

func TestRequireOwnerRefusesOtherWhitelistedUser(t *testing.T) {
	withOwnerConfig(t, testOwnerChatID, testOwnerChatID, testOtherChatID)
	fixture := newOwnerTestFixture(t)
	if requireOwner(fixture.ctx, fixture.messageUpdate(testOtherChatID)) {
		t.Fatal("requireOwner(non-owner) = true, want false")
	}
	want := i18n.T(i18nk.BotMsgCommonErrorNotOwner)
	if fixture.sent == nil || fixture.sent.Message != want {
		t.Fatalf("refusal = %+v, want %q", fixture.sent, want)
	}
}

func TestRequireOwnerRefusesWhenNoOwnerResolved(t *testing.T) {
	// No whitelisted user exists, so no owner can be resolved and every
	// owner-only action stays closed.
	withOwnerConfig(t, 0)
	fixture := newOwnerTestFixture(t)
	if requireOwner(fixture.ctx, fixture.messageUpdate(testOtherChatID)) {
		t.Fatal("requireOwner without a resolved owner = true, want false")
	}
	if fixture.sent == nil {
		t.Fatal("no refusal message was sent")
	}
}

func TestRequireOwnerAnswersCallbackWithAlert(t *testing.T) {
	withOwnerConfig(t, testOwnerChatID, testOwnerChatID, testOtherChatID)
	fixture := newOwnerTestFixture(t)
	update := &ext.Update{CallbackQuery: &tg.UpdateBotCallbackQuery{
		UserID:  testOtherChatID,
		Peer:    &tg.PeerUser{UserID: testOtherChatID},
		MsgID:   1,
		QueryID: 7,
		Data:    []byte("update"),
	}}
	if requireOwner(fixture.ctx, update) {
		t.Fatal("requireOwner(callback from non-owner) = true, want false")
	}
	if fixture.alerted == nil || fixture.alerted.QueryID != 7 || !fixture.alerted.Alert {
		t.Fatalf("callback answer = %+v, want an alert for query 7", fixture.alerted)
	}
	if fixture.sent != nil {
		t.Fatalf("callback refusal sent a message: %+v", fixture.sent.Message)
	}
}
