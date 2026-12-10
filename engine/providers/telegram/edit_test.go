package telegram

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"chapp/core"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

func TestEditUsesExistingNativePeerAndMessageID(t *testing.T) {
	const text = "testo modificato"
	var requests []*tg.MessagesEditMessageRequest
	provider := rpcTestProvider(t, func(_ context.Context, input bin.Encoder, output bin.Decoder) error {
		request, ok := input.(*tg.MessagesEditMessageRequest)
		if !ok {
			return fmt.Errorf("unexpected edit request %T", input)
		}
		requests = append(requests, request)
		output.(*tg.UpdatesBox).Updates = &tg.Updates{}
		return nil
	})
	for _, target := range []struct {
		id   string
		peer tg.InputPeerClass
	}{
		{"user:42", &tg.InputPeerUser{UserID: 42, AccessHash: 70}},
		{"chat:42", &tg.InputPeerChat{ChatID: 42}},
		{"channel:42", &tg.InputPeerChannel{ChannelID: 42, AccessHash: 71}},
	} {
		original := core.Message{ID: "201", ChatID: target.id, Outgoing: true}
		if err := provider.Edit(t.Context(), original, text); err != nil {
			t.Fatal(err)
		}
		request := requests[len(requests)-1]
		if got, present := request.GetMessage(); !present || got != text || request.ID != 201 || !reflect.DeepEqual(request.Peer, target.peer) {
			t.Errorf("unexpected edit request for %s: %v", target.id, request)
		}
	}
}

func TestEditRejectsInvalidOrReceivedMessagesBeforeRPC(t *testing.T) {
	provider := rpcTestProvider(t, func(_ context.Context, input bin.Encoder, _ bin.Decoder) error {
		t.Fatalf("unexpected edit RPC %T", input)
		return nil
	})
	for _, original := range []core.Message{
		{ChatID: "chat:42", ID: "202"},
		{ChatID: "chat:42", ID: "2147483648", Outgoing: true},
		{ChatID: "chat:42", ID: "0", Outgoing: true},
	} {
		if err := provider.Edit(t.Context(), original, "nuovo testo"); err == nil {
			t.Fatalf("accepted invalid edit for message %+v", original)
		}
	}
}

func TestEditTreatsAlreadyAppliedTextAsSuccess(t *testing.T) {
	provider := rpcTestProvider(t, func(_ context.Context, _ bin.Encoder, _ bin.Decoder) error {
		return tgerr.New(400, "MESSAGE_NOT_MODIFIED")
	})
	original := core.Message{ChatID: "chat:42", ID: "201", Outgoing: true}
	if err := provider.Edit(t.Context(), original, "nuovo testo"); err != nil {
		t.Fatalf("got an error for an already-applied edit: %v", err)
	}
}

func TestMessageEventKeepsEditedHistoryAndEmitsLiveEditsAsDeltas(t *testing.T) {
	provider := rpcTestProvider(t, func(_ context.Context, input bin.Encoder, _ bin.Decoder) error {
		return fmt.Errorf("unexpected normalization RPC %T", input)
	})
	conn := provider.connection
	entities := tg.Entities{Chats: map[int64]*tg.Chat{42: {Title: "Gruppo"}}}
	message := tg.Message{ID: 201, PeerID: &tg.PeerChat{ChatID: 42}, Message: "testo corretto", Date: 100}
	message.SetEditDate(120)

	edited := conn.messageEvent(t.Context(), entities, &message, core.Event{EditOnly: true})
	if !edited.EditOnly || edited.History || edited.Chat != nil || edited.Message == nil || !edited.Message.Edited ||
		edited.Message.ID != "201" || edited.Message.ChatID != "chat:42" || edited.Message.Text != message.Message || edited.Message.Time != 100 {
		t.Fatalf("unexpected live edit delta: %+v, message %+v", edited, edited.Message)
	}

	history := conn.messageEvent(t.Context(), entities, &message, core.Event{History: true})
	if !history.History || history.EditOnly || history.Message == nil || !history.Message.Edited {
		t.Fatalf("unexpected edited history: %+v, message %+v", history, history.Message)
	}

	message.EditDate = 0
	added := conn.messageEvent(t.Context(), entities, &message, core.Event{})
	if added.EditOnly || added.History || added.Chat == nil || added.Message == nil || added.Message.Edited {
		t.Fatalf("unexpected new message: %+v, message %+v", added, added.Message)
	}
}
