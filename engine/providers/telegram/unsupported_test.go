package telegram

import (
	"bytes"
	"context"
	"fmt"
	"testing"
	"time"

	"chapp/core"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
)

func TestUnsupportedTelegramMessageNormalizesLiveAndHistory(t *testing.T) {
	provider := rpcTestProvider(t, func(_ context.Context, input bin.Encoder, _ bin.Decoder) error {
		return fmt.Errorf("unexpected normalization RPC %T", input)
	})
	native := &tg.Message{
		ID: 19, PeerID: &tg.PeerUser{UserID: 42}, Date: 100, Message: "our meeting point",
		Media:   &tg.MessageMediaGeo{Geo: &tg.GeoPoint{Lat: 42, Long: 12}},
		ReplyTo: &tg.MessageReplyHeader{ReplyToMsgID: 18},
	}
	native.SetReactions(tg.MessageReactions{Results: []tg.ReactionCount{{Reaction: &tg.ReactionEmoji{Emoticon: "👍"}, Count: 1}}})
	asOf := time.Unix(150, 0)
	events := []core.Event{
		provider.connection.messageEvent(t.Context(), tg.Entities{}, native, core.Event{}),
		provider.connection.historyMessageEvent(t.Context(), tg.Entities{}, native, asOf),
	}
	for _, event := range events {
		message := event.Message
		if message == nil || message.ID != "19" || message.Sequence != 19 || message.ChatID != "user:42" || message.SenderID != "user:42" ||
			message.Time != 100 || message.Outgoing || message.Text != "our meeting point" || message.Media != nil || message.ReplyTo == nil ||
			message.ReplyTo.ID != "18" || message.Unsupported == nil || message.Unsupported.Kind != "messageMediaGeo" ||
			len(event.Reactions) != 1 || (event.History && !event.Reactions[0].AsOf.Equal(asOf)) {
			t.Fatalf("unexpected unsupported message: %+v", message)
		}
		buffer := bin.Buffer{Buf: bytes.Clone(message.Unsupported.Payload)}
		decoded, err := tg.DecodeMessageMedia(&buffer)
		geo, ok := decoded.(*tg.MessageMediaGeo)
		if err != nil || !ok || geo.Geo.(*tg.GeoPoint).Lat != 42 || buffer.Len() != 0 {
			t.Fatalf("unexpected Telegram TL payload: %v", err)
		}
	}
}

func TestUnsupportedTelegramMessageExcludesPrivateMediaAndNonMessages(t *testing.T) {
	provider := rpcTestProvider(t, func(_ context.Context, input bin.Encoder, _ bin.Decoder) error {
		return fmt.Errorf("unexpected normalization RPC %T", input)
	})
	peer := &tg.PeerUser{UserID: 42}
	native := tg.Message{ID: 19, PeerID: peer, Date: 100}
	geo := &tg.MessageMediaGeo{Geo: &tg.GeoPoint{Lat: 42, Long: 12}}
	for _, test := range []struct {
		name  string
		media tg.MessageMediaClass
		apply func(*tg.Message)
	}{
		{"nil", nil, nil},
		{"empty", &tg.MessageMediaEmpty{}, nil},
		{"empty location", &tg.MessageMediaGeo{Geo: &tg.GeoPointEmpty{}}, nil},
		{"typed nil", (*tg.MessageMediaGeo)(nil), nil},
		{"link preview", &tg.MessageMediaWebPage{Webpage: &tg.WebPagePending{ID: 23}}, nil},
		{"inaccessible photo", &tg.MessageMediaPhoto{Photo: &tg.PhotoEmpty{ID: 23}}, nil},
		{"TTL photo", &tg.MessageMediaPhoto{Photo: &tg.Photo{ID: 23}, TTLSeconds: 30}, nil},
		{"TTL message", geo, func(message *tg.Message) { message.TTLPeriod = 30 }},
		{"protected message", geo, func(message *tg.Message) { message.Noforwards = true }},
		{"restricted message", geo, func(message *tg.Message) { message.RestrictionReason = []tg.RestrictionReason{{Reason: "restricted"}} }},
		{"invalid ID", geo, func(message *tg.Message) { message.ID = 0 }},
		{"invalid peer ID", geo, func(message *tg.Message) { message.PeerID = &tg.PeerChannel{} }},
		{"nil peer", geo, func(message *tg.Message) { message.PeerID = (*tg.PeerUser)(nil) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			message := native
			message.Media = test.media
			if test.apply != nil {
				test.apply(&message)
			}
			if got := provider.connection.messageEvent(t.Context(), tg.Entities{}, &message, core.Event{}); got.Message != nil {
				t.Fatalf("unexpected message: %+v", got.Message)
			}
		})
	}
	protected := native
	protected.PeerID, protected.Media = &tg.PeerChannel{ChannelID: 42}, geo
	protectedEntities := tg.Entities{Channels: map[int64]*tg.Channel{42: {ID: 42, Noforwards: true}}}
	if got := provider.connection.messageEvent(t.Context(), protectedEntities, &protected, core.Event{}); got.Message != nil {
		t.Fatalf("unexpected protected channel message: %+v", got.Message)
	}
	for _, value := range []tg.MessageClass{&tg.MessageEmpty{ID: native.ID}, &tg.MessageService{ID: native.ID, PeerID: peer, Date: native.Date, Action: &tg.MessageActionHistoryClear{}}} {
		if got := provider.connection.messageEvent(t.Context(), tg.Entities{}, value, core.Event{}); got.Message != nil {
			t.Fatalf("unexpected service message: %+v", got.Message)
		}
	}
	native.Media = &tg.MessageMediaWebPage{Webpage: &tg.WebPagePending{ID: 23}}
	native.Message = "https://example.com"
	if got := provider.connection.messageEvent(t.Context(), tg.Entities{}, &native, core.Event{}); got.Message == nil || got.Message.Unsupported != nil || got.Message.Text != native.Message {
		t.Fatalf("ordinary link was not preserved: %+v", got.Message)
	}
}

func TestUnsupportedTelegramNativeMarkerAndEncodeFailure(t *testing.T) {
	provider := rpcTestProvider(t, func(_ context.Context, input bin.Encoder, _ bin.Decoder) error {
		return fmt.Errorf("unexpected normalization RPC %T", input)
	})
	message := &tg.Message{ID: 19, PeerID: &tg.PeerUser{UserID: 42}, Date: 100, Media: &tg.MessageMediaUnsupported{}}
	event := provider.connection.messageEvent(t.Context(), tg.Entities{}, message, core.Event{})
	if event.Message == nil || event.Message.Unsupported == nil || event.Message.Unsupported.Kind != "messageMediaUnsupported" ||
		len(event.Message.Unsupported.Payload) != 4 {
		t.Fatalf("native unsupported marker was lost: %+v", event.Message)
	}

	message.Media = &tg.MessageMediaToDo{Todo: tg.TodoList{Title: tg.TextWithEntities{
		Text: "todo", Entities: []tg.MessageEntityClass{nil},
	}}}
	event = provider.connection.messageEvent(t.Context(), tg.Entities{}, message, core.Event{})
	if event.Message == nil || event.Message.Unsupported == nil || event.Message.Unsupported.Kind != "messageMediaToDo" ||
		len(event.Message.Unsupported.Payload) != 0 {
		t.Fatalf("encoding failure should retain only the native kind: %+v", event.Message)
	}
	message.SetEditDate(120)
	message.Message = "new caption"
	if event = provider.connection.messageEvent(t.Context(), tg.Entities{}, message, core.Event{EditOnly: true}); event.Message != nil {
		t.Fatalf("unsupported edit became a message: %+v", event.Message)
	}
}

func TestUnsupportedTelegramPollDoesNotCapturePrivateNestedMedia(t *testing.T) {
	provider := rpcTestProvider(t, func(_ context.Context, input bin.Encoder, _ bin.Decoder) error {
		return fmt.Errorf("unexpected normalization RPC %T", input)
	})
	poll := &tg.MessageMediaPoll{
		Poll: tg.Poll{ID: 10, Question: tg.TextWithEntities{Text: "Question?"}, Answers: []tg.PollAnswerClass{
			&tg.PollAnswer{Text: tg.TextWithEntities{Text: "One"}, Option: []byte{1}},
			&tg.PollAnswer{Text: tg.TextWithEntities{Text: "Two"}, Option: []byte{2}},
		}},
	}
	message := &tg.Message{ID: 19, PeerID: &tg.PeerUser{UserID: 42}, Date: 100, Media: poll}
	event := provider.connection.messageEvent(t.Context(), tg.Entities{}, message, core.Event{})
	if event.Message == nil || event.Message.Unsupported == nil || event.Message.Unsupported.Kind != "messageMediaPoll" ||
		len(event.Message.Unsupported.Payload) == 0 {
		t.Fatalf("ordinary poll was lost: %+v", event.Message)
	}
	poll.Poll.Answers[0].(*tg.PollAnswer).SetMedia(&tg.MessageMediaPhoto{Photo: &tg.Photo{ID: 23}, TTLSeconds: 30})
	event = provider.connection.messageEvent(t.Context(), tg.Entities{}, message, core.Event{})
	if event.Message == nil || event.Message.Unsupported == nil || event.Message.Unsupported.Kind != "messageMediaPoll" ||
		len(event.Message.Unsupported.Payload) != 0 {
		t.Fatalf("private attachment entered poll diagnostics: %+v", event.Message)
	}
}
