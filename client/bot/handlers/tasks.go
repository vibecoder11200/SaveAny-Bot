package handlers

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/log"
	"github.com/gotd/td/telegram/message/markup"
	"github.com/gotd/td/tg"
	"github.com/krau/SaveAny-Bot/client/bot/handlers/utils/msgelem"
	userclient "github.com/krau/SaveAny-Bot/client/user"
	"github.com/krau/SaveAny-Bot/common/i18n"
	"github.com/krau/SaveAny-Bot/common/i18n/i18nk"
	"github.com/krau/SaveAny-Bot/core"
	"github.com/krau/SaveAny-Bot/core/retry"
	"github.com/krau/SaveAny-Bot/database"
	"github.com/krau/SaveAny-Bot/pkg/queue"
	"github.com/krau/SaveAny-Bot/pkg/tcbdata"
	"github.com/krau/mygotg/dispatcher"
	"github.com/krau/mygotg/ext"
)

const taskListLimit = 10

func handleTasksCmd(ctx *ext.Context, update *ext.Update) error {
	ctx.Reply(update, ext.ReplyTextString(taskMenuText()), &ext.ReplyOpts{
		Markup: taskMenuMarkup(),
	})
	return dispatcher.EndGroups
}

func taskMenuText() string {
	return i18n.T(i18nk.BotMsgTasksMenuTitle) + "\n\n" + i18n.T(i18nk.BotMsgTasksMenuHint)
}

func taskMenuMarkup() *tg.ReplyInlineMarkup {
	return &tg.ReplyInlineMarkup{Rows: []tg.KeyboardInlineButtonRow{
		{Buttons: []tg.KeyboardInlineButton{
			markup.Callback(i18n.T(i18nk.BotMsgTasksMenuRunning), fmt.Appendf(nil, "%s running", tcbdata.TypeTask)),
			markup.Callback(i18n.T(i18nk.BotMsgTasksMenuQueued), fmt.Appendf(nil, "%s queued", tcbdata.TypeTask)),
		}},
		{Buttons: []tg.KeyboardInlineButton{
			markup.Callback(i18n.T(i18nk.BotMsgTasksMenuFailed), fmt.Appendf(nil, "%s failed", tcbdata.TypeTask)),
		}},
	}}
}

func taskBackMarkup() *tg.ReplyInlineMarkup {
	return &tg.ReplyInlineMarkup{Rows: []tg.KeyboardInlineButtonRow{{
		Buttons: []tg.KeyboardInlineButton{
			markup.Callback(i18n.T(i18nk.BotMsgTasksMenuBack), fmt.Appendf(nil, "%s menu", tcbdata.TypeTask)),
		},
	}}}
}

func handleTaskCallback(ctx *ext.Context, update *ext.Update) error {
	args := strings.Fields(string(update.CallbackQuery.Data))
	if len(args) < 2 {
		return fmt.Errorf("invalid callback data: %q", update.CallbackQuery.Data)
	}
	switch args[1] {
	case "menu":
		return editTaskMenu(ctx, update)
	case "running":
		return editRunningTasks(ctx, update)
	case "queued":
		return editQueuedTasks(ctx, update)
	case "failed":
		return editFailedTasks(ctx, update)
	default:
		return editTaskMenu(ctx, update)
	}
}

func editTaskMenu(ctx *ext.Context, update *ext.Update) error {
	ctx.EditMessage(chatID(update), &tg.MessagesEditMessageRequest{
		ID:          update.CallbackQuery.GetMsgID(),
		Message:     taskMenuText(),
		ReplyMarkup: taskMenuMarkup(),
	})
	return dispatcher.EndGroups
}

type taskListItem struct {
	ID      string
	Title   string
	Created time.Time
	// OwnerID is copied from the queue entry so a listing can be scoped.
	OwnerID uint
	// Position is the 1-based queue slot; 0 = not shown (running list).
	Position int
}

func taskItems(tasks []queue.TaskInfo) []taskListItem {
	items := make([]taskListItem, 0, len(tasks))
	for _, task := range tasks {
		items = append(items, taskListItem{ID: task.ID, Title: task.Title, Created: task.Created, OwnerID: task.OwnerID})
	}
	return items
}

// queuedTaskItems numbers the items by queue slot so users can tell when
// their task will start.
func queuedTaskItems(tasks []queue.TaskInfo) []taskListItem {
	items := taskItems(tasks)
	for i := range items {
		items[i].Position = i + 1
	}
	return items
}

// filterTaskInfos keeps the tasks a viewer may see. Ownership is checked on
// the queue entry, which is set at creation and survives a restart through the
// task record.
func filterTaskInfos(tasks []queue.TaskInfo, scope taskListScope) []queue.TaskInfo {
	kept := make([]queue.TaskInfo, 0, len(tasks))
	for _, task := range tasks {
		if scope.allowsOwner(task.OwnerID) {
			kept = append(kept, task)
		}
	}
	return kept
}

// filterTaskItems keeps the list items whose owner the viewer may see. The
// position carried by each item is preserved.
func filterTaskItems(items []taskListItem, scope taskListScope) []taskListItem {
	kept := make([]taskListItem, 0, len(items))
	for _, item := range items {
		if scope.allowsOwner(item.OwnerID) {
			kept = append(kept, item)
		}
	}
	return kept
}

func taskListText(title string, total int, items []taskListItem) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s (%d)", title, total)
	limit := min(len(items), taskListLimit)
	for i := 0; i < limit; i++ {
		item := items[i]
		if item.Position > 0 {
			fmt.Fprintf(&b, "\n\n#%d %s: %s\n%s: %s\n%s: %s",
				item.Position,
				i18n.T(i18nk.BotMsgTasksFieldId), item.ID,
				i18n.T(i18nk.BotMsgTasksFieldTitle), item.Title,
				i18n.T(i18nk.BotMsgTasksFieldCreated), item.Created.In(time.Local).Format("2006-01-02 15:04:05"),
			)
		} else {
			fmt.Fprintf(&b, "\n\n%s: %s\n%s: %s\n%s: %s",
				i18n.T(i18nk.BotMsgTasksFieldId), item.ID,
				i18n.T(i18nk.BotMsgTasksFieldTitle), item.Title,
				i18n.T(i18nk.BotMsgTasksFieldCreated), item.Created.In(time.Local).Format("2006-01-02 15:04:05"),
			)
		}
	}
	if len(items) > limit {
		fmt.Fprintf(&b, "\n\n%s", i18n.T(i18nk.BotMsgTasksTruncatedNote, map[string]any{"Count": len(items)}))
	}
	return b.String()
}

func cancelTaskRows(items []taskListItem) []tg.KeyboardInlineButtonRow {
	rows := make([]tg.KeyboardInlineButtonRow, 0, min(len(items), taskListLimit)+1)
	for i := 0; i < min(len(items), taskListLimit); i++ {
		rows = append(rows, tg.KeyboardInlineButtonRow{Buttons: []tg.KeyboardInlineButton{
			markup.Callback(i18n.T(i18nk.BotMsgTasksCancelButton), fmt.Appendf(nil, "%s %s", tcbdata.TypeCancel, items[i].ID)),
		}})
	}
	return rows
}

func editRunningTasks(ctx *ext.Context, update *ext.Update) error {
	scope := taskListScopeFor(ctx, update)
	tasks := filterTaskInfos(core.GetRunningTasks(ctx), scope)
	var text string
	markup := taskBackMarkup()
	if len(tasks) == 0 {
		text = i18n.T(i18nk.BotMsgTasksRunningEmpty)
	} else {
		items := taskItems(tasks)
		text = taskListText(i18n.T(i18nk.BotMsgTasksRunningTitle), len(items), items)
		markup.Rows = append(cancelTaskRows(items), markup.Rows...)
	}
	ctx.EditMessage(chatID(update), &tg.MessagesEditMessageRequest{
		ID:          update.CallbackQuery.GetMsgID(),
		Message:     text,
		ReplyMarkup: markup,
	})
	return dispatcher.EndGroups
}

func editQueuedTasks(ctx *ext.Context, update *ext.Update) error {
	scope := taskListScopeFor(ctx, update)
	// Number by global queue slot first, then filter: a task's position must
	// reflect the real queue, not its rank inside the viewer's slice.
	items := filterTaskItems(queuedTaskItems(core.GetQueuedTasks(ctx)), scope)
	var text string
	markup := taskBackMarkup()
	if len(items) == 0 {
		text = i18n.T(i18nk.BotMsgTasksQueuedEmpty)
	} else {
		text = taskListText(i18n.T(i18nk.BotMsgTasksQueuedTitle), len(items), items)
		markup.Rows = append(cancelTaskRows(items), markup.Rows...)
	}
	ctx.EditMessage(chatID(update), &tg.MessagesEditMessageRequest{
		ID:          update.CallbackQuery.GetMsgID(),
		Message:     text,
		ReplyMarkup: markup,
	})
	return dispatcher.EndGroups
}

func editFailedTasks(ctx *ext.Context, update *ext.Update) error {
	scope := taskListScopeFor(ctx, update)
	failed, _, err := database.ListTaskRecords(ctx, scope.listFilter("failed", taskListLimit))
	if err != nil {
		return err
	}
	partial, _, err := database.ListTaskRecords(ctx, scope.listFilter("partial", taskListLimit))
	if err != nil {
		return err
	}
	records := mergeFinishedTaskRecords(failed, partial, taskListLimit)
	var text string
	rows := make([]tg.KeyboardInlineButtonRow, 0, len(records)+1)
	if len(records) == 0 {
		text = i18n.T(i18nk.BotMsgTasksFailedEmpty)
	} else {
		var b strings.Builder
		fmt.Fprintf(&b, "%s (%d)", i18n.T(i18nk.BotMsgTasksFailedTitle), len(records))
		for _, record := range records {
			fmt.Fprintf(&b, "\n\n%s: %s\n%s: %s\n%s: %s",
				i18n.T(i18nk.BotMsgTasksFieldId), record.TaskID,
				i18n.T(i18nk.BotMsgTasksFieldTitle), record.Title,
				i18n.T(i18nk.BotMsgTasksFieldStatus), record.Status,
			)
			rows = append(rows, tg.KeyboardInlineButtonRow{Buttons: []tg.KeyboardInlineButton{
				markup.Callback(i18n.T(i18nk.BotMsgTasksRetryButton), fmt.Appendf(nil, "%s %s", tcbdata.TypeRetry, record.TaskID)),
			}})
		}
		text = b.String()
	}
	rows = append(rows, taskBackMarkup().Rows...)
	ctx.EditMessage(chatID(update), &tg.MessagesEditMessageRequest{
		ID:          update.CallbackQuery.GetMsgID(),
		Message:     text,
		ReplyMarkup: &tg.ReplyInlineMarkup{Rows: rows},
	})
	return dispatcher.EndGroups
}

func handleRetryCallback(ctx *ext.Context, update *ext.Update) error {
	args := strings.Fields(string(update.CallbackQuery.Data))
	if len(args) < 2 {
		return fmt.Errorf("invalid callback data: %q", update.CallbackQuery.Data)
	}
	taskID := args[1]
	record, err := database.GetTaskRecord(ctx, taskID)
	if err != nil {
		log.FromContext(ctx).Errorf("failed to load task record %s: %v", taskID, err)
		ctx.AnswerCallback(msgelem.AlertCallbackAnswer(update.CallbackQuery.GetQueryID(), i18n.T(i18nk.BotMsgRetryErrorFailed, map[string]any{
			"Error": err.Error(),
		})))
		return dispatcher.EndGroups
	}
	if !authorizeTaskOwner(ctx, update, record.OwnerUserID) {
		return dispatcher.EndGroups
	}
	candidates := []*ext.Context{ctx}
	if uc := userclient.GetCtx(); uc != nil {
		candidates = append(candidates, uc)
	}
	newID, count, err := retry.FailedTask(ctx, candidates, taskID)
	if err != nil {
		log.FromContext(ctx).Errorf("failed to retry task %s: %v", taskID, err)
		ctx.AnswerCallback(msgelem.AlertCallbackAnswer(update.CallbackQuery.GetQueryID(), i18n.T(i18nk.BotMsgRetryErrorFailed, map[string]any{
			"Error": err.Error(),
		})))
		return dispatcher.EndGroups
	}
	ctx.EditMessage(chatID(update), &tg.MessagesEditMessageRequest{
		ID:      update.CallbackQuery.GetMsgID(),
		Message: i18n.T(i18nk.BotMsgRetryInfoStarted, map[string]any{"TaskID": newID, "Count": count}),
	})
	return dispatcher.EndGroups
}

// mergeFinishedTaskRecords combines the failed and partial listings into one
// newest-first list. Each query is already ordered newest first, but truncating
// them before the merge would starve one status whenever the other fills the
// limit, so the merge sorts the union and only then takes the limit.
func mergeFinishedTaskRecords(failed, partial []database.TaskRecord, limit int) []database.TaskRecord {
	records := make([]database.TaskRecord, 0, len(failed)+len(partial))
	records = append(records, failed...)
	records = append(records, partial...)
	slices.SortStableFunc(records, func(a, b database.TaskRecord) int {
		return b.CreatedAt.Compare(a.CreatedAt)
	})
	if limit > 0 && len(records) > limit {
		records = records[:limit]
	}
	return records
}
