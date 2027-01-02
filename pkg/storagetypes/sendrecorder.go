package storagetypes

import (
	"context"

	"github.com/gotd/td/tg"
)

// SendRecord is one message a storage delivered: the storage path it holds, the
// chat it landed in, its message id, and its position inside an album (0 for a
// single message). Telegram reports all of this in the send result, and the
// ledger is only as good as what gets recorded, so a backend hands the record
// to the caller instead of dropping it.
type SendRecord struct {
	Path          string
	ChatID        int64
	MessageID     int64
	GroupPosition int
}

type sendRecorderContextKey struct{}

// WithSendRecorder registers the callback that receives delivery records.
func WithSendRecorder(ctx context.Context, rec func(SendRecord)) context.Context {
	if rec == nil {
		return ctx
	}
	return context.WithValue(ctx, sendRecorderContextKey{}, rec)
}

// RecordSend reports one delivered message. It is a no-op when no recorder is
// installed, so every send path can report unconditionally.
func RecordSend(ctx context.Context, record SendRecord) {
	if rec, ok := ctx.Value(sendRecorderContextKey{}).(func(SendRecord)); ok && rec != nil {
		rec(record)
	}
}

// DeliveredMessageIDs extracts the delivered message ids from a send result in
// delivery order. Telegram answers a batch send with either full messages or,
// for containers, one update-message-id per media; albums keep the send order,
// which is what maps a path to its message. An empty result means the answer
// carried no usable ids, and the caller must treat the mapping as unknown.
func DeliveredMessageIDs(updates tg.UpdatesClass) []int64 {
	switch result := updates.(type) {
	case *tg.Updates:
		ids := make([]int64, 0, len(result.Updates))
		for _, update := range result.Updates {
			switch entry := update.(type) {
			case *tg.UpdateNewMessage:
				if message, ok := entry.Message.(*tg.Message); ok {
					ids = append(ids, int64(message.ID))
				}
			case *tg.UpdateNewChannelMessage:
				if message, ok := entry.Message.(*tg.Message); ok {
					ids = append(ids, int64(message.ID))
				}
			case *tg.UpdateMessageID:
				ids = append(ids, int64(entry.ID))
			}
		}
		return ids
	case *tg.UpdateShortSentMessage:
		return []int64{int64(result.ID)}
	case *tg.UpdatesCombined:
		ids := make([]int64, 0, len(result.Updates))
		for _, update := range result.Updates {
			switch entry := update.(type) {
			case *tg.UpdateNewMessage:
				if message, ok := entry.Message.(*tg.Message); ok {
					ids = append(ids, int64(message.ID))
				}
			case *tg.UpdateNewChannelMessage:
				if message, ok := entry.Message.(*tg.Message); ok {
					ids = append(ids, int64(message.ID))
				}
			case *tg.UpdateMessageID:
				ids = append(ids, int64(entry.ID))
			}
		}
		return ids
	default:
		return nil
	}
}
