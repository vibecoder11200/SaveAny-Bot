package handlers

import (
	"github.com/krau/SaveAny-Bot/client/bot/handlers/utils/msgelem"
	"github.com/krau/SaveAny-Bot/common/i18n"
	"github.com/krau/SaveAny-Bot/common/i18n/i18nk"
	"github.com/krau/SaveAny-Bot/settings"
	"github.com/krau/mygotg/ext"
)

// requireOwner reports whether the update was sent by the instance owner and
// replies with one generic refusal when it was not. The owner is resolved by
// settings.OwnerChatID; when no owner is designated (0) every owner-only
// action stays closed.
func requireOwner(ctx *ext.Context, update *ext.Update) bool {
	if owner := settings.OwnerChatID(ctx); owner != 0 && responsibleUserID(update) == owner {
		return true
	}
	message := i18n.T(i18nk.BotMsgCommonErrorNotOwner)
	if update.CallbackQuery != nil {
		ctx.AnswerCallback(msgelem.AlertCallbackAnswer(update.CallbackQuery.GetQueryID(), message))
		return false
	}
	ctx.Reply(update, ext.ReplyTextString(message), nil)
	return false
}
