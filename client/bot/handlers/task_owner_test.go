package handlers

import (
	"path/filepath"
	"testing"

	"github.com/gotd/td/tg"
	"github.com/krau/SaveAny-Bot/config"
	"github.com/krau/SaveAny-Bot/database"
	"github.com/krau/SaveAny-Bot/pkg/tcbdata"
	"github.com/krau/mygotg/ext"
)

// A storage prompt belongs to the user who asked for it: a group member who
// presses the button must not inherit the requester's storage selection.
func TestCallbackOwnerRejectsForeignClicker(t *testing.T) {
	data := tcbdata.Add{RequesterUserID: 7, RequesterChatID: 777}
	if _, ok := callbackOwner(data, 9); ok {
		t.Fatal("a click from another user must be rejected")
	}
	owner, ok := callbackOwner(data, 7)
	if !ok || owner != 7 {
		t.Fatalf("matching click = (%d, %v), want (7, true)", owner, ok)
	}
}

// Prompts cached before requesters were recorded keep working, attributed to
// the clicker.
func TestCallbackOwnerFallsBackForLegacyPrompts(t *testing.T) {
	owner, ok := callbackOwner(tcbdata.Add{}, 11)
	if !ok || owner != 11 {
		t.Fatalf("legacy prompt = (%d, %v), want (11, true)", owner, ok)
	}
}

func TestTaskListScopeSeparatesOwners(t *testing.T) {
	ownerScope := taskListScope{ownerID: 1, seeAll: true}
	userScope := taskListScope{ownerID: 2}
	if !ownerScope.allowsOwner(1) || !ownerScope.allowsOwner(2) || !ownerScope.allowsOwner(0) {
		t.Fatal("the resolved owner must see every task, including ownerless rows")
	}
	if !userScope.allowsOwner(2) {
		t.Fatal("a user must see their own tasks")
	}
	if userScope.allowsOwner(1) || userScope.allowsOwner(0) {
		t.Fatal("a user must not see another user's tasks or ownerless ones")
	}

	filter := ownerScope.listFilter("failed", 5)
	if filter.OwnerUserID != nil {
		t.Fatal("the owner view must not filter by owner")
	}
	userFilter := userScope.listFilter("failed", 5)
	if userFilter.OwnerUserID == nil || *userFilter.OwnerUserID != 2 {
		t.Fatalf("user filter owner = %v, want 2", userFilter.OwnerUserID)
	}
}

// Owner mapping happens in users.id space: the configured owner is a Telegram
// chat id, and the two may differ.
func TestResolveOwnerUserIDUsesUsersIDNotChatID(t *testing.T) {
	const chatID = 880001
	user := withCommandDB(t, chatID)
	if user.ID == uint(chatID) {
		t.Skip("the fixture produced users.id == chat_id; the mapping is not observable")
	}
	ownerMapping.mu.Lock()
	ownerMapping.chatID, ownerMapping.userID = 0, 0
	ownerMapping.mu.Unlock()
	if got := resolveOwnerUserID(t.Context()); got != user.ID {
		t.Fatalf("resolveOwnerUserID = %d, want users.id %d (chat id %d)", got, user.ID, chatID)
	}
}

// A failed mapping must not be cached: user rows are created through the API at
// any time, so the owner has to start working without a restart.
func TestResolveOwnerUserIDRetriesMissingRow(t *testing.T) {
	const chatID = 880004
	original := config.C()
	t.Cleanup(func() { config.Set(original) })
	database.Init(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Error(err)
		}
	})
	cfg := config.C()
	cfg.Users = []config.UserConfig{{ID: chatID, Enabled: true}}
	cfg.Web.OwnerChatID = chatID
	config.Set(cfg)
	ownerMapping.mu.Lock()
	ownerMapping.chatID, ownerMapping.userID = 0, 0
	ownerMapping.mu.Unlock()
	t.Cleanup(func() {
		ownerMapping.mu.Lock()
		ownerMapping.chatID, ownerMapping.userID = 0, 0
		ownerMapping.mu.Unlock()
	})

	if got := resolveOwnerUserID(t.Context()); got != 0 {
		t.Fatalf("resolveOwnerUserID without a user row = %d, want 0", got)
	}
	if err := database.CreateUser(t.Context(), chatID); err != nil {
		t.Fatal(err)
	}
	user, err := database.GetUserByChatID(t.Context(), chatID)
	if err != nil {
		t.Fatal(err)
	}
	if got := resolveOwnerUserID(t.Context()); got != user.ID {
		t.Fatalf("resolveOwnerUserID after the row appeared = %d, want %d", got, user.ID)
	}
}

// A callback update from another chat must not act on a task it does not own.
func TestAuthorizeTaskOwnerDeniesForeignUser(t *testing.T) {
	const ownerChatID = 880002
	owner := withCommandDB(t, ownerChatID)
	fixture := newCmdFixture(t, ownerChatID)

	callback := func(chatID int64) *ext.Update {
		peer := &tg.PeerUser{UserID: chatID}
		query := &tg.UpdateBotCallbackQuery{
			UserID:  chatID,
			QueryID: 1,
			MsgID:   1,
			Peer:    peer,
			Data:    []byte("cancel task-1"),
		}
		return &ext.Update{
			CallbackQuery: query,
			UpdateClass:   query,
			Entities:      fixture.ctx.Entities,
		}
	}

	if !authorizeTaskOwner(fixture.ctx, callback(ownerChatID), owner.ID) {
		t.Fatal("the recorded owner must be allowed")
	}
	otherChatID := int64(880003)
	owners := config.C()
	owners.Users = append(owners.Users, config.UserConfig{ID: otherChatID, Enabled: true})
	config.Set(owners)
	if authorizeTaskOwner(fixture.ctx, callback(otherChatID), owner.ID) {
		t.Fatal("another whitelisted user must not act on the owner's task")
	}
	if authorizeTaskOwner(fixture.ctx, callback(otherChatID), 0) {
		t.Fatal("a regular user must not act on ownerless tasks")
	}
}
