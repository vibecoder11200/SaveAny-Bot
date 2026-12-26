package telegram

import (
	"context"
	"testing"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram/message"
	"github.com/gotd/td/tg"
	storconfig "github.com/krau/SaveAny-Bot/config/storage"
)

// captureInvoker records the single RPC a send produces and answers with an
// empty result, so a test can assert what would have gone on the wire.
type captureInvoker struct {
	req bin.Encoder
}

func (c *captureInvoker) Invoke(_ context.Context, input bin.Encoder, _ bin.Decoder) error {
	c.req = input
	return nil
}

func sendThroughBuilder(t *testing.T, topicID int) *tg.MessagesSendMessageRequest {
	t.Helper()
	inv := &captureInvoker{}
	sender := message.NewSender(tg.NewClient(inv))
	st := &Telegram{config: storconfig.TelegramStorageConfig{TopicID: topicID}}
	if _, err := st.sendBuilder(sender.To(&tg.InputPeerChannel{ChannelID: 99, AccessHash: 7})).
		Text(context.Background(), "test"); err != nil {
		t.Fatalf("send: %v", err)
	}
	req, ok := inv.req.(*tg.MessagesSendMessageRequest)
	if !ok {
		t.Fatalf("captured %T, want *tg.MessagesSendMessageRequest", inv.req)
	}
	return req
}

// TestSendBuilderRoutesIntoConfiguredTopic proves every send is addressed to
// the configured forum topic by replying to its root message.
func TestSendBuilderRoutesIntoConfiguredTopic(t *testing.T) {
	req := sendThroughBuilder(t, 4242)
	reply, ok := req.ReplyTo.(*tg.InputReplyToMessage)
	if !ok {
		t.Fatalf("ReplyTo = %T (%v), want *tg.InputReplyToMessage", req.ReplyTo, req.ReplyTo)
	}
	if reply.ReplyToMsgID != 4242 {
		t.Fatalf("ReplyToMsgID = %d, want 4242", reply.ReplyToMsgID)
	}
}

// TestSendBuilderOmitsReplyWithoutTopic guards the default: topic_id = 0 must
// not reply to anything, or a plain chat would quote an unrelated message.
func TestSendBuilderOmitsReplyWithoutTopic(t *testing.T) {
	req := sendThroughBuilder(t, 0)
	if req.ReplyTo != nil {
		t.Fatalf("ReplyTo = %v, want nil with topic_id 0", req.ReplyTo)
	}
}

func TestTelegramStorageRejectsNegativeTopicID(t *testing.T) {
	cfg := storconfig.TelegramStorageConfig{ChatID: -1001234567890, TopicID: -1}
	if err := cfg.Validate(); err == nil {
		t.Fatal("Validate accepted a negative topic_id")
	}
}
