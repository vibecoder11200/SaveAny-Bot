package handlers

import (
	"context"
	"sync"

	"github.com/charmbracelet/log"
	"github.com/krau/SaveAny-Bot/client/bot/handlers/utils/msgelem"
	"github.com/krau/SaveAny-Bot/common/i18n"
	"github.com/krau/SaveAny-Bot/common/i18n/i18nk"
	"github.com/krau/SaveAny-Bot/database"
	"github.com/krau/SaveAny-Bot/pkg/tcbdata"
	"github.com/krau/SaveAny-Bot/settings"
	"github.com/krau/mygotg/ext"
)

// requesterUserID resolves the users.id a task belongs to from the chat id of
// the user responsible for the update. 0 means the user row is unknown, and
// the task is then ownerless: it stays visible only to the resolved owner.
func requesterUserID(ctx context.Context, userChatID int64) uint {
	if userChatID == 0 {
		return 0
	}
	user, err := database.GetUserByChatID(ctx, userChatID)
	if err != nil {
		log.FromContext(ctx).Debugf("No user row for chat %d; task will be ownerless: %v", userChatID, err)
		return 0
	}
	return user.ID
}

// ownerMapping caches the users.id of the configured owner chat. The cache is
// keyed by the chat id, so changing the owner in the console invalidates it on
// the next lookup instead of surviving in a boot-time snapshot. Only a resolved
// mapping is cached; a chat with no user row is retried on the next lookup.
var ownerMapping struct {
	mu     sync.Mutex
	chatID int64
	userID uint
}

// resolveOwnerUserID maps the configured owner chat id to users.id. The two
// spaces are different — users.id is a database row, the owner setting is a
// Telegram chat id — so every comparison happens in users.id space. 0 means no
// owner is configured or the chat has no user row.
func resolveOwnerUserID(ctx context.Context) uint {
	chatID := settings.OwnerChatID(ctx)
	if chatID == 0 {
		return 0
	}
	ownerMapping.mu.Lock()
	defer ownerMapping.mu.Unlock()
	if ownerMapping.chatID == chatID {
		return ownerMapping.userID
	}
	user, err := database.GetUserByChatID(ctx, chatID)
	if err != nil {
		// Not cached: an owner whose user row is created later (the API is the
		// only thing that creates them) must start working on the next lookup
		// instead of waiting for a restart.
		log.FromContext(ctx).Warnf("Configured owner chat %d has no user row; owner override is off: %v", chatID, err)
		return 0
	}
	ownerMapping.chatID = chatID
	ownerMapping.userID = user.ID
	return user.ID
}

// callbackOwner resolves the owner of a storage-prompt callback. The stored
// requester wins, so a prompt shown in a group cannot be claimed by whoever
// presses the button; a click from anyone else is rejected (ok=false). Prompts
// cached before requesters were recorded fall back to the clicker.
func callbackOwner(data tcbdata.Add, clickerUserID uint) (ownerID uint, ok bool) {
	if data.RequesterUserID == 0 {
		return clickerUserID, true
	}
	if data.RequesterUserID != clickerUserID {
		return 0, false
	}
	return data.RequesterUserID, true
}

// requesterID resolves the users.id of whoever triggered this update.
func requesterID(ctx context.Context, update *ext.Update) uint {
	return requesterUserID(ctx, responsibleUserID(update))
}

// authorizeTaskOwner reports whether the update may act on a task owned by
// ownerID, and answers with a generic failure when it may not. The recorded
// owner and the configured owner are the only identities allowed; ownerless
// tasks (created by the API or before ownership existed) belong to the
// configured owner alone, so a regular user cannot reach them by guessing an
// ID from a log line.
func authorizeTaskOwner(ctx *ext.Context, update *ext.Update, ownerID uint) bool {
	requester := requesterID(ctx, update)
	if ownerID != 0 && requester == ownerID {
		return true
	}
	if resolved := resolveOwnerUserID(ctx); resolved != 0 && resolved == requester {
		return true
	}
	log.FromContext(ctx).Warnf("Rejected task action for user %d: task owner is %d", requester, ownerID)
	ctx.AnswerCallback(msgelem.AlertCallbackAnswer(update.CallbackQuery.GetQueryID(), i18n.T(i18nk.BotMsgCommonErrorNotOwner, nil)))
	return false
}

// taskListScope decides which tasks a viewer may list: their own rows, or
// every row when the viewer is the configured owner.
type taskListScope struct {
	ownerID uint
	seeAll  bool
}

func taskListScopeFor(ctx context.Context, update *ext.Update) taskListScope {
	requester := requesterID(ctx, update)
	resolved := resolveOwnerUserID(ctx)
	return taskListScope{ownerID: requester, seeAll: requester != 0 && requester == resolved}
}

// allowsOwner reports whether a task owned by ownerID is visible in this scope.
func (s taskListScope) allowsOwner(ownerID uint) bool {
	return s.seeAll || ownerID == s.ownerID
}

// listFilter returns the database filter for finished tasks in this scope. The
// owner sees every row, so the filter stays empty for them.
func (s taskListScope) listFilter(status string, limit int) database.TaskFilter {
	filter := database.TaskFilter{Status: status, Limit: limit}
	if !s.seeAll {
		ownerID := s.ownerID
		filter.OwnerUserID = &ownerID
	}
	return filter
}
