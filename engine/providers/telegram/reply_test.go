package telegram

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"chapp/core"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
)

func TestSendReplyUsesTelegramNativeMessageReference(t *testing.T) {
	var requests []*tg.MessagesSendMessageRequest
	provider := rpcTestProvider(t, func(_ context.Context, input bin.Encoder, output bin.Decoder) error {
		request, ok := input.(*tg.MessagesSendMessageRequest)
		if !ok {
			return fmt.Errorf("unexpected send request %T", input)
		}
		requests = append(requests, request)
		output.(*tg.UpdatesBox).Updates = &tg.UpdateShortSentMessage{ID: 201, Date: 456}
		return nil
	})
	for _, target := range []struct {
		chat string
		peer tg.InputPeerClass
	}{
		{"user:42", &tg.InputPeerUser{UserID: 42, AccessHash: 70}},
		{"chat:42", &tg.InputPeerChat{ChatID: 42}},
		{"channel:42", &tg.InputPeerChannel{ChannelID: 42, AccessHash: 71}},
	} {
		original := &core.Message{ID: "123", ChatID: target.chat, Text: "testo originale"}
		msg, err := provider.Send(t.Context(), target.chat, "risposta", original)
		if err != nil || msg.ID != "201" || msg.ChatID != target.chat || msg.Text != "risposta" {
			t.Fatalf("unexpected result for %s: %+v, error %v", target.chat, msg, err)
		}
		request := requests[len(requests)-1]
		value, present := request.GetReplyTo()
		reply, ok := value.(*tg.InputReplyToMessage)
		if !present || !ok || reply.ReplyToMsgID != 123 || reply.ReplyToPeerID != nil || !reflect.DeepEqual(request.Peer, target.peer) {
			t.Fatalf("unexpected native reply request for %s: %v", target.chat, request)
		}
	}
	if _, err := provider.Send(t.Context(), "chat:42", "messaggio normale", nil); err != nil {
		t.Fatal(err)
	}
	if value, present := requests[len(requests)-1].GetReplyTo(); present || value != nil {
		t.Fatalf("a regular message unexpectedly has a reply header: %v", value)
	}
}

func TestSendReplyRejectsInvalidOrForeignTarget(t *testing.T) {
	provider := rpcTestProvider(t, func(_ context.Context, input bin.Encoder, _ bin.Decoder) error {
		t.Fatalf("unexpected send RPC for an invalid reply %T", input)
		return nil
	})
	for _, target := range []*core.Message{{ID: "0"}, {ID: "2147483648"}, {ID: "123", ChatID: "chat:43"}} {
		if _, err := provider.Send(t.Context(), "chat:42", "risposta", target); err == nil {
			t.Fatalf("accepted invalid reply target %+v", target)
		}
	}
}

func TestReplyQuoteUsesOnlyVisibleSameChatTarget(t *testing.T) {
	chat := &tg.PeerChannel{ChannelID: 42}
	for _, test := range []struct {
		name   string
		header tg.MessageReplyHeaderClass
		want   *core.Quote
	}{
		{"ordinary", &tg.MessageReplyHeader{ReplyToMsgID: 12}, &core.Quote{ID: "12"}},
		{"explicit same chat", &tg.MessageReplyHeader{ReplyToMsgID: 12, ReplyToPeerID: chat}, &core.Quote{ID: "12"}},
		{"quoted excerpt", &tg.MessageReplyHeader{ReplyToMsgID: 12, QuoteText: "una parte"}, &core.Quote{ID: "12", Text: "una parte"}},
		{"explicit target in topic", &tg.MessageReplyHeader{ForumTopic: true, ReplyToMsgID: 12, ReplyToTopID: 10}, &core.Quote{ID: "12"}},
		{"explicit quote of topic root", &tg.MessageReplyHeader{ForumTopic: true, ReplyToMsgID: 10, Quote: true, QuoteText: "tema"}, &core.Quote{ID: "10", Text: "tema"}},
		{"thread root alone", &tg.MessageReplyHeader{ReplyToTopID: 10}, nil},
		{"topic membership", &tg.MessageReplyHeader{ForumTopic: true, ReplyToMsgID: 10}, nil},
		{"topic root repeated", &tg.MessageReplyHeader{ForumTopic: true, ReplyToMsgID: 10, ReplyToTopID: 10}, nil},
		{"foreign peer of same numeric ID", &tg.MessageReplyHeader{ReplyToMsgID: 12, ReplyToPeerID: &tg.PeerChat{ChatID: 42}}, nil},
		{"foreign peer of same type", &tg.MessageReplyHeader{ReplyToMsgID: 12, ReplyToPeerID: &tg.PeerChannel{ChannelID: 43}}, nil},
		{"scheduled message", &tg.MessageReplyHeader{ReplyToMsgID: 12, ReplyToScheduled: true}, nil},
		{"ephemeral message", &tg.MessageReplyHeader{ReplyToMsgID: 12, ReplyToEphemeral: true}, nil},
		{"story", &tg.MessageReplyStoryHeader{}, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			message := &tg.Message{ID: 22, PeerID: chat, ReplyTo: test.header}
			if got := replyQuote(message, "channel:42"); !reflect.DeepEqual(got, test.want) {
				t.Errorf("reply quote = %+v, want %+v", got, test.want)
			}
		})
	}
}

func TestLiveMessagesAndHistoryBothIncludeNativeReply(t *testing.T) {
	provider := rpcTestProvider(t, func(_ context.Context, input bin.Encoder, _ bin.Decoder) error {
		return fmt.Errorf("unexpected message normalization RPC %T", input)
	})
	message := &tg.Message{
		ID: 22, PeerID: &tg.PeerChat{ChatID: 42}, Message: "risposta",
		ReplyTo: &tg.MessageReplyHeader{ReplyToMsgID: 12},
	}
	for _, history := range []bool{false, true} {
		event := provider.connection.messageEvent(t.Context(), tg.Entities{}, message, core.Event{History: history})
		if event.Message == nil || event.Message.ReplyTo == nil || event.Message.ReplyTo.ID != "12" || event.History != history {
			t.Fatalf("missing reply metadata on history=%t: %+v", history, event.Message)
		}
	}
}
