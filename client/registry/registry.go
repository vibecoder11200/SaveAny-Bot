package registry

import (
	"sync"

	"github.com/krau/mygotg/ext"
)

// The bot context cannot be reached from storage code: the bot package imports
// the handlers, which import the storages, so a storage that needs to act on a
// chat through the bot account would close an import cycle. The bot publishes
// its context here instead, and storages read it from this leaf package.
var (
	botMu  sync.RWMutex
	botExt *ext.Context
)

// SetBotContext records the running bot's client context. Passing nil clears it,
// which is what shutdown does.
func SetBotContext(ctx *ext.Context) {
	botMu.Lock()
	botExt = ctx
	botMu.Unlock()
}

// BotContext returns the bot's client context, or nil while the bot is not
// running.
func BotContext() *ext.Context {
	botMu.RLock()
	defer botMu.RUnlock()
	return botExt
}
