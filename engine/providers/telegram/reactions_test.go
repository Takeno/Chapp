package telegram

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"chapp/core"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

func TestTelegramMessagesIncludeStandardReactionSummaries(t *testing.T) {
	provider := rpcTestProvider(t, func(_ context.Context, input bin.Encoder, _ bin.Decoder) error {
		return fmt.Errorf("unexpected reaction RPC %T", input)
	})
	heart := tg.ReactionCount{Reaction: &tg.ReactionEmoji{Emoticon: "❤"}, Count: 3}
	heart.SetChosenOrder(0)
	native := &tg.Message{ID: 201, PeerID: &tg.PeerChat{ChatID: 42}, Message: "ciao"}
	native.SetReactions(tg.MessageReactions{Results: []tg.ReactionCount{
		heart,
		{Reaction: &tg.ReactionEmoji{Emoticon: "👍"}, Count: 1},
		{Reaction: &tg.ReactionCustomEmoji{DocumentID: 891}, Count: 5},
		{Reaction: &tg.ReactionPaid{}, Count: 13},
	}})
	want := []core.ReactionUpdate{{ChatID: "chat:42", MessageID: "201", Summary: []core.Reaction{
		{Emoji: "❤️", Count: 3, Mine: true},
		{Emoji: "👍", Count: 1},
	}}}
	for _, historical := range []bool{false, true} {
		event := provider.connection.messageEvent(t.Context(), tg.Entities{}, native, core.Event{History: historical})
		if event.Message == nil || event.History != historical || !reflect.DeepEqual(event.Reactions, want) {
			t.Fatalf("unexpected message event: %+v", event)
		}
	}
}

func TestTelegramReactionOnlyEditDoesNotEditMessageText(t *testing.T) {
	provider := rpcTestProvider(t, func(_ context.Context, input bin.Encoder, _ bin.Decoder) error {
		return fmt.Errorf("unexpected reaction RPC %T", input)
	})
	native := &tg.Message{ID: 201, PeerID: &tg.PeerChat{ChatID: 42}, Message: "ciao"}
	native.SetReactions(tg.MessageReactions{Min: true, Results: []tg.ReactionCount{
		{Reaction: &tg.ReactionEmoji{Emoticon: "👍"}, Count: 2},
	}})
	event := provider.connection.messageEvent(t.Context(), tg.Entities{}, native, core.Event{EditOnly: true})
	want := []core.ReactionUpdate{{ChatID: "chat:42", MessageID: "201", KeepMine: true, Summary: []core.Reaction{{Emoji: "👍", Count: 2}}}}
	if event.EditOnly || event.Message != nil || event.Chat != nil || !reflect.DeepEqual(event.Reactions, want) {
		t.Fatalf("unexpected reaction-only edit event: %+v", event)
	}
}

func TestTelegramHistoryWithoutReactionsIncludesAnEmptySnapshot(t *testing.T) {
	provider := rpcTestProvider(t, func(_ context.Context, input bin.Encoder, _ bin.Decoder) error {
		return fmt.Errorf("unexpected reaction RPC %T", input)
	})
	native := &tg.Message{ID: 201, PeerID: &tg.PeerChat{ChatID: 42}, Message: "ciao"}
	asOf := time.Now()
	event := provider.connection.historyMessageEvent(t.Context(), tg.Entities{}, native, asOf)
	want := []core.ReactionUpdate{{ChatID: "chat:42", MessageID: "201", AsOf: asOf, Summary: []core.Reaction{}}}
	if event.Message == nil || !reflect.DeepEqual(event.Reactions, want) {
		t.Fatalf("unexpected reaction history event: %+v", event)
	}
}

func TestTelegramPushClearsReactionsWithoutPublishingAMessage(t *testing.T) {
	dispatcher := tg.NewUpdateDispatcher()
	var events []core.Event
	registerReactions(dispatcher, func(event core.Event) { events = append(events, event) })
	native := &tg.UpdateShort{Update: &tg.UpdateMessageReactions{Peer: &tg.PeerChat{ChatID: 42}, MsgID: 201}}
	if err := dispatcher.Handle(t.Context(), native); err != nil {
		t.Fatal(err)
	}
	want := []core.Event{{Reactions: []core.ReactionUpdate{{ChatID: "chat:42", MessageID: "201", Summary: []core.Reaction{}}}}}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("unexpected pushed reaction events: %+v", events)
	}
}

func TestSetReactionPreservesChosenCustomEmojiAndReturnsTheTargetSummary(t *testing.T) {
	chat := &tg.PeerChannel{ChannelID: 42}
	inputPeer := &tg.InputPeerChannel{ChannelID: 42, AccessHash: 71}
	older := &tg.ReactionCustomEmoji{DocumentID: 811}
	newer := &tg.ReactionCustomEmoji{DocumentID: 812}
	confirmation := &tg.UpdateMessageReactions{Peer: chat, MsgID: 201, Reactions: tg.MessageReactions{Min: true, Results: []tg.ReactionCount{
		{Reaction: &tg.ReactionEmoji{Emoticon: "❤"}, Count: 3},
	}}}
	var sent int
	provider := rpcTestProvider(t, func(_ context.Context, input bin.Encoder, output bin.Decoder) error {
		switch request := input.(type) {
		case *tg.MessagesGetMessagesReactionsRequest:
			if !reflect.DeepEqual(request.Peer, inputPeer) || !reflect.DeepEqual(request.ID, []int{201}) {
				t.Fatalf("unexpected fetch request: %v", request)
			}
			current := []tg.ReactionCount{
				{Reaction: newer, Count: 1},
				{Reaction: &tg.ReactionEmoji{Emoticon: "👍"}, Count: 1},
				{Reaction: &tg.ReactionPaid{}, Count: 3},
				{Reaction: older, Count: 1},
				{Reaction: &tg.ReactionCustomEmoji{DocumentID: 804}, Count: 2},
			}
			current[0].SetChosenOrder(7)
			current[1].SetChosenOrder(2)
			current[2].SetChosenOrder(2)
			current[3].SetChosenOrder(0)
			output.(*tg.UpdatesBox).Updates = &tg.Updates{Updates: []tg.UpdateClass{
				&tg.UpdateMessageReactions{Peer: chat, MsgID: 201, Reactions: tg.MessageReactions{Results: current}},
			}}
		case *tg.MessagesSendReactionRequest:
			sent++
			want := []tg.ReactionClass{older, newer, &tg.ReactionEmoji{Emoticon: "❤"}}
			got, present := request.GetReaction()
			if !present || request.MsgID != 201 || !reflect.DeepEqual(request.Peer, inputPeer) || !reflect.DeepEqual(got, want) {
				t.Fatalf("unexpected mutation request: %v", request)
			}
			output.(*tg.UpdatesBox).Updates = &tg.UpdatesCombined{Updates: []tg.UpdateClass{
				confirmation,
				&tg.UpdateMessageReactions{Peer: &tg.PeerChannel{ChannelID: 99}, MsgID: 201},
			}}
		default:
			return fmt.Errorf("unexpected reaction RPC %T", input)
		}
		return nil
	})
	update, err := provider.SetReaction(t.Context(), core.Message{ID: "201", ChatID: "channel:42"}, "❤️")
	want := &core.ReactionUpdate{ChatID: "channel:42", MessageID: "201", Summary: []core.Reaction{{Emoji: "❤️", Count: 3, Mine: true}}}
	if err != nil || sent != 1 || !reflect.DeepEqual(update, want) {
		t.Fatalf("unexpected native confirmation: %+v, %v, %d sends", update, err, sent)
	}
	dispatcher := tg.NewUpdateDispatcher()
	var echo core.Event
	registerReactions(dispatcher, func(event core.Event) { echo = event })
	if err := dispatcher.Handle(t.Context(), &tg.UpdateShort{Update: confirmation}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(echo.Reactions, []core.ReactionUpdate{*want}) {
		t.Fatalf("confirmation loses our selection when dispatched: %+v", echo)
	}
}

func TestSetReactionOmitsReactionVectorToRemoveTheLastSelection(t *testing.T) {
	provider := rpcTestProvider(t, func(_ context.Context, input bin.Encoder, output bin.Decoder) error {
		switch request := input.(type) {
		case *tg.MessagesGetMessagesReactionsRequest:
			output.(*tg.UpdatesBox).Updates = &tg.Updates{}
		case *tg.MessagesSendReactionRequest:
			if _, present := request.GetReaction(); present || request.Reaction != nil || request.MsgID != 201 {
				t.Fatalf("unexpected mutation request: %v", request)
			}
			return tgerr.New(400, "MESSAGE_NOT_MODIFIED")
		default:
			return fmt.Errorf("unexpected reaction RPC %T", input)
		}
		return nil
	})
	update, err := provider.SetReaction(t.Context(), core.Message{ID: "201", ChatID: "chat:42"}, "")
	if err != nil || update != nil {
		t.Fatalf("unexpected idempotent confirmation: %+v, %v", update, err)
	}
}

func TestTelegramReactionSnapshotClearsMissingIDsAndIgnoresUnrelatedUpdates(t *testing.T) {
	asOf := time.Now()
	peer := &tg.PeerChat{ChatID: 42}
	native := &tg.Updates{Updates: []tg.UpdateClass{
		&tg.UpdateMessageReactions{Peer: peer, MsgID: 201, Reactions: tg.MessageReactions{Results: []tg.ReactionCount{
			{Reaction: &tg.ReactionEmoji{Emoticon: "👍"}, Count: 3},
		}}},
		&tg.UpdateMessageReactions{Peer: &tg.PeerChannel{ChannelID: 42}, MsgID: 203},
		&tg.UpdateMessageReactions{Peer: peer, MsgID: 204},
	}}
	event := reactionSnapshotEvent(native, "chat:42", []int{201, 202}, asOf)
	want := core.Event{Reactions: []core.ReactionUpdate{
		{ChatID: "chat:42", MessageID: "201", AsOf: asOf, Summary: []core.Reaction{{Emoji: "👍", Count: 3}}},
		{ChatID: "chat:42", MessageID: "202", AsOf: asOf, Summary: []core.Reaction{}},
	}}
	if !reflect.DeepEqual(event, want) {
		t.Fatalf("unexpected refresh event: %+v", event)
	}
}

func TestRefreshReactionsRequestsOnePeerAndOnlyTheRequestedMessages(t *testing.T) {
	var calls int
	provider := rpcTestProvider(t, func(_ context.Context, input bin.Encoder, output bin.Decoder) error {
		calls++
		want := &tg.MessagesGetMessagesReactionsRequest{Peer: &tg.InputPeerChat{ChatID: 42}, ID: []int{201, 202}}
		if !reflect.DeepEqual(input, want) {
			t.Fatalf("unexpected fetch request: %v", input)
		}
		output.(*tg.UpdatesBox).Updates = &tg.Updates{}
		return nil
	})
	if err := provider.RefreshReactions(t.Context(), "chat:42", []string{"201", "202"}); err != nil {
		t.Fatal(err)
	}
	if err := provider.RefreshReactions(t.Context(), "chat:42", []string{"201", "0"}); err == nil {
		t.Fatal("accepted an invalid Telegram message ID")
	}
	if calls != 1 {
		t.Fatalf("got %d fetches, want one", calls)
	}
}
