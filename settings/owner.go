package settings

import (
	"context"
	"strconv"
	"strings"
	"sync"

	"github.com/charmbracelet/log"

	"github.com/krau/SaveAny-Bot/config"
	"github.com/krau/SaveAny-Bot/database"
)

// ownerChatIDKey persists the instance owner's chat ID once it has been
// captured. meta.* keys are skipped by settings.Load, so the value is pure
// bookkeeping and never a config group.
const ownerChatIDKey = "meta.owner_chat_id"

// Owner sources, reported in the boot log so the acting account is auditable.
const (
	OwnerSourceSetting   = "web.owner_chat_id"
	OwnerSourcePersisted = "meta.owner_chat_id"
	OwnerSourceFirstUser = "first whitelisted user"
	OwnerSourceNone      = "none"
)

var (
	ownerMu     sync.Mutex
	ownerCached bool
	ownerChatID int64
	ownerSource string
)

// OwnerChatID returns the instance owner's chat ID, or 0 when it cannot be
// determined. Resolution order:
//
//  1. web.owner_chat_id — an explicit designation from the console or config.
//     It is validated against the whitelist on write and on load, so a stored
//     value always names an enabled user; 0 clears it.
//  2. meta.owner_chat_id — the value an earlier boot captured. It is honored
//     only while that account is still whitelisted.
//  3. The first whitelisted user ordered by users.id, persisted to
//     meta.owner_chat_id so restarts keep the same owner. Creation order is a
//     fallback, not a designation: an installation that cares which account
//     owns the bot should set web.owner_chat_id.
//
// Until a value resolves, 0 is returned and callers must keep the gates backed
// by it closed.
func OwnerChatID(ctx context.Context) int64 {
	id, _ := ResolveOwner(ctx)
	return id
}

// ResolveOwner returns the owner chat ID and the source that produced it.
func ResolveOwner(ctx context.Context) (int64, string) {
	if explicit := config.C().Web.OwnerChatID; explicit != 0 {
		return explicit, OwnerSourceSetting
	}
	ownerMu.Lock()
	defer ownerMu.Unlock()
	if ownerCached {
		return ownerChatID, ownerSource
	}
	id, source := resolveFallbackOwner(ctx)
	if id != 0 {
		ownerChatID, ownerCached, ownerSource = id, true, source
	}
	return id, source
}

// LogOwner records the acting owner and how it was resolved. It runs once at
// boot and after every settings reload so a silently moved owner cannot go
// unnoticed.
func LogOwner(ctx context.Context) {
	id, source := ResolveOwner(ctx)
	if id == 0 {
		log.Warn("No instance owner resolved: no whitelisted user exists yet")
		return
	}
	log.Info("Instance owner resolved", "chat_id", id, "source", source)
}

// invalidateOwnerCache drops the memoized fallback so the next resolution
// re-reads the whitelist, e.g. after users changed.
func invalidateOwnerCache() {
	ownerMu.Lock()
	ownerCached = false
	ownerChatID = 0
	ownerSource = ""
	ownerMu.Unlock()
}

func resolveFallbackOwner(ctx context.Context) (int64, string) {
	whitelist := config.C().GetUsersID()
	value, ok, err := database.GetSetting(ctx, ownerChatIDKey)
	if err != nil {
		log.Errorf("Failed to read the persisted owner chat id: %v", err)
	}
	if ok {
		if id, perr := strconv.ParseInt(strings.TrimSpace(value), 10, 64); perr == nil && id != 0 {
			if !containsChatID(whitelist, id) {
				log.Warn("Persisted owner chat id is no longer whitelisted, resolving a new owner", "chat_id", id)
			} else {
				return id, OwnerSourcePersisted
			}
		} else {
			// A stored but unparsable value was never a valid capture; take a
			// fresh one rather than staying gated off forever.
			log.Warn("Persisted owner chat id is unparsable, capturing a new one", "value", value)
		}
	}
	if len(whitelist) == 0 {
		return 0, OwnerSourceNone
	}
	owner := whitelist[0]
	if err := database.SetSetting(ctx, ownerChatIDKey, strconv.FormatInt(owner, 10)); err != nil {
		// Not cached: the next call retries the capture instead of the
		// instance staying ownerless for its whole lifetime.
		log.Errorf("Failed to persist the owner chat id: %v", err)
		return 0, OwnerSourceNone
	}
	return owner, OwnerSourceFirstUser
}

func containsChatID(ids []int64, id int64) bool {
	for _, candidate := range ids {
		if candidate == id {
			return true
		}
	}
	return false
}
