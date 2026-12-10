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

func TestOutgoingReadUsesExactPrivateMessageAndHonorsPrivacy(t *testing.T) {
	const stamp = 1_767_011_234
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var lookedUp []int
	provider := rpcTestProvider(t, func(_ context.Context, input bin.Encoder, output bin.Decoder) error {
		request := input.(*tg.MessagesGetOutboxReadDateRequest)
		if !reflect.DeepEqual(request.Peer, &tg.InputPeerUser{UserID: 42, AccessHash: 70}) {
			return fmt.Errorf("unexpected read-date route %v", request.Peer)
		}
		lookedUp = append(lookedUp, request.MsgID)
		if request.MsgID == 45 {
			return tgerr.New(403, "USER_PRIVACY_RESTRICTED")
		}
		output.(*tg.OutboxReadDate).Date = stamp
		return nil
	})
	conn := provider.connection
	dispatcher := tg.NewUpdateDispatcher()
	conn.registerOutboxReads(dispatcher)
	events := make(chan core.OutgoingRead, 8)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		conn.runOutboxReads(ctx, func(event core.OutgoingRead) { events <- event })
	}()
	defer func() { cancel(); <-stopped }()
	peer := &tg.PeerUser{UserID: 42}
	err := dispatcher.Handle(ctx, &tg.Updates{Updates: []tg.UpdateClass{
		&tg.UpdateReadHistoryOutbox{Peer: peer, MaxID: 44},
		&tg.UpdateReadHistoryOutbox{Peer: peer, MaxID: 44},
		&tg.UpdateReadHistoryOutbox{Peer: &tg.PeerChat{ChatID: 42}, MaxID: 67},
		&tg.UpdateReadHistoryOutbox{Peer: peer, MaxID: 45},
		&tg.UpdateReadHistoryOutbox{Peer: peer, MaxID: 46},
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []core.OutgoingRead{
		{ChatID: "user:42", MessageIDs: []string{"44"}, ReadAt: stamp},
		{ChatID: "user:42", MessageIDs: []string{"45"}, ReadAt: -1},
		{ChatID: "user:42", MessageIDs: []string{"46"}, ReadAt: -1},
	} {
		select {
		case got := <-events:
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("got receipt %+v, want %+v", got, want)
			}
		case <-ctx.Done():
			t.Fatal("receipt not published")
		}
	}
	if !reflect.DeepEqual(lookedUp, []int{44, 45}) {
		t.Fatalf("unexpected timestamp lookups: %v", lookedUp)
	}
}

func TestHistoryQueuesReadDateForLastReadOutgoingMessage(t *testing.T) {
	native := &tg.PeerUser{UserID: 42}
	provider := rpcTestProvider(t, func(_ context.Context, input bin.Encoder, output bin.Decoder) error {
		if _, ok := input.(*tg.MessagesGetHistoryRequest); !ok {
			return fmt.Errorf("unexpected history request %T", input)
		}
		output.(*tg.MessagesMessagesBox).Messages = &tg.MessagesMessages{Messages: []tg.MessageClass{
			&tg.Message{ID: 52, PeerID: native, Message: "not read", Out: true},
			&tg.Message{ID: 51, PeerID: native, Message: "incoming"},
			&tg.Message{ID: 50, PeerID: native, Message: "read", Out: true},
			&tg.Message{ID: 48, PeerID: native, Message: "previous", Out: true},
		}}
		return nil
	})
	conn := provider.connection
	conn.registerOutboxReads(tg.NewUpdateDispatcher())
	if err := conn.loadHistory(t.Context(), recentDialog{peer: native, readOutboxMax: 51}); err != nil {
		t.Fatal(err)
	}
	select {
	case lookup := <-conn.outboxReads:
		if lookup.peer.UserID != 42 || lookup.id != 50 || !lookup.history {
			t.Fatalf("unexpected initial read-date lookup: %+v", lookup)
		}
	default:
		t.Fatal("expected an initial read-date lookup")
	}
}

func TestOutboxReadDateFloodWaitPreservesConfirmedReadWithoutRetrying(t *testing.T) {
	lookups := 0
	provider := rpcTestProvider(t, func(_ context.Context, input bin.Encoder, _ bin.Decoder) error {
		if _, ok := input.(*tg.MessagesGetOutboxReadDateRequest); !ok {
			return fmt.Errorf("unexpected read-date request %T", input)
		}
		lookups++
		return tgerr.New(420, "FLOOD_WAIT_60")
	})
	conn := provider.connection
	policy := outboxReadPolicy{privatePeers: make(map[int64]bool)}
	for _, id := range []int{44, 45} {
		if date := conn.outboxReadDate(t.Context(), &policy, outboxRead{peer: tg.PeerUser{UserID: 42}, id: id}); date != -1 {
			t.Fatalf("expected confirmed read with unknown time for %d, got %d", id, date)
		}
	}
	if lookups != 1 {
		t.Fatalf("flood wait caused %d date requests, want 1", lookups)
	}
}
