package handlers

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/gotd/td/constant"
	userclient "github.com/krau/SaveAny-Bot/client/user"
	"github.com/krau/SaveAny-Bot/common/i18n"
	"github.com/krau/SaveAny-Bot/common/i18n/i18nk"
	"github.com/krau/SaveAny-Bot/common/utils/tgutil"
	"github.com/krau/mygotg/dispatcher"
	"github.com/krau/mygotg/ext"
	"github.com/krau/mygotg/types"
)

// handleIdCmd resolves a chat reference to the title, type and numeric ID
// accepted by /save. A bare /id reports the current chat; an argument may be
// a numeric ID or a @username. The userbot is preferred so public channels the
// bot is not a member of resolve too.
func handleIdCmd(ctx *ext.Context, update *ext.Update) error {
	args := strings.Fields(string(update.EffectiveMessage.Text))
	if len(args) > 2 {
		ctx.Reply(update, ext.ReplyTextString(i18n.T(i18nk.BotMsgChatidUsage)), nil)
		return dispatcher.EndGroups
	}
	if len(args) == 1 {
		chat := update.EffectiveChat()
		if chat == nil {
			ctx.Reply(update, ext.ReplyTextString(i18n.T(i18nk.BotMsgChatidUsage)), nil)
			return dispatcher.EndGroups
		}
		title, typ := chatTitleAndType(chat)
		replyChatID(ctx, update, title, typ, chatID(update))
		return dispatcher.EndGroups
	}

	tctx := ctx
	if uctx := userclient.GetCtx(); uctx != nil {
		tctx = uctx
	}
	arg := strings.TrimPrefix(strings.TrimSpace(args[1]), "@")
	if arg == "" {
		ctx.Reply(update, ext.ReplyTextString(i18n.T(i18nk.BotMsgChatidUsage)), nil)
		return dispatcher.EndGroups
	}

	if id, err := strconv.ParseInt(arg, 10, 64); err == nil {
		// Numeric references are validated (and normalized to Bot API style)
		// without a network round trip; the title is only known when the
		// reference is the current chat.
		resolved, err := tgutil.ParseChatID(tctx, strconv.FormatInt(id, 10))
		if err != nil {
			replyChatIDResolveError(ctx, update, err)
			return dispatcher.EndGroups
		}
		if resolved == chatID(update) {
			if chat := update.EffectiveChat(); chat != nil {
				title, typ := chatTitleAndType(chat)
				replyChatID(ctx, update, title, typ, resolved)
				return dispatcher.EndGroups
			}
		}
		ctx.Reply(update, ext.ReplyTextString(i18n.T(i18nk.BotMsgChatidInfoId, map[string]any{
			"Type": chatKindFromID(resolved),
			"ID":   resolved,
		})), nil)
		return dispatcher.EndGroups
	}

	chat, err := tctx.ResolveUsername(arg)
	if err != nil {
		replyChatIDResolveError(ctx, update, err)
		return dispatcher.EndGroups
	}
	if chat.GetID() == 0 {
		replyChatIDResolveError(ctx, update, fmt.Errorf("no chat found for username: %s", arg))
		return dispatcher.EndGroups
	}
	title, typ := chatTitleAndType(chat)
	replyChatID(ctx, update, title, typ, tgutil.MarkedIDForChat(chat))
	return dispatcher.EndGroups
}

func replyChatID(ctx *ext.Context, update *ext.Update, title, typ string, id int64) {
	ctx.Reply(update, ext.ReplyTextString(i18n.T(i18nk.BotMsgChatidInfo, map[string]any{
		"Title": title,
		"Type":  typ,
		"ID":    id,
	})), nil)
}

func replyChatIDResolveError(ctx *ext.Context, update *ext.Update, err error) {
	ctx.Reply(update, ext.ReplyTextString(i18n.T(i18nk.BotMsgChatidErrorResolveFailed, map[string]any{
		"Error": err.Error(),
	})), nil)
}

// chatKindFromID derives the chat type from a Bot API style ID: channels carry
// the -100 prefix, basic groups are negative, users positive.
func chatKindFromID(id int64) string {
	switch {
	case id > 0:
		return "user"
	case constant.TDLibPeerID(id).IsChannel():
		return "channel"
	case constant.TDLibPeerID(id).IsChat():
		return "group"
	default:
		return "unknown"
	}
}

func chatTitleAndType(chat types.EffectiveChat) (title, typ string) {
	switch c := chat.(type) {
	case *types.Channel:
		if c.Megagroup {
			return c.Title, "group"
		}
		return c.Title, "channel"
	case *types.User:
		return strings.TrimSpace(c.FirstName + " " + c.LastName), "user"
	case *types.Chat:
		return c.Title, "chat"
	}
	return "", "unknown"
}
