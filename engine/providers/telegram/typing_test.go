package telegram

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/gotd/td/bin"
	gotd "github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/peers"
	"github.com/gotd/td/telegram/updates"
	"github.com/gotd/td/telegram/user"
	"github.com/gotd/td/tg"
)

func TestTypingUpdatesRouteToConversationAndSender(t *testing.T) {
	conn := &connection{cache: &peers.InmemoryCache{}}
	actors := tg.Entities{Users: map[int64]*tg.User{42: {FirstName: "Ada"}}}
	ctx := context.Background()
	sender := &tg.PeerUser{UserID: 42}
	for _, target := range []tg.PeerClass{sender, &tg.PeerChat{ChatID: 7}, &tg.PeerChannel{ChannelID: 7}} {
		started := conn.typingUpdate(ctx, 40, actors, target, sender, &tg.SendMessageTypingAction{})
		if started == nil || started.ChatID != chatID(target) || started.SenderID != "user:42" || started.Sender != "Ada" || !started.Active {
			t.Fatalf("unexpected typing start for %v: %+v", target, started)
		}
		stopped := conn.typingUpdate(ctx, 40, actors, target, sender, &tg.SendMessageCancelAction{})
		if stopped == nil || stopped.ChatID != started.ChatID || stopped.SenderID != started.SenderID || stopped.Active {
			t.Fatalf("unexpected typing cancellation for %v: %+v", target, stopped)
		}
	}
	if update := conn.typingUpdate(ctx, 42, actors, &tg.PeerChat{ChatID: 7}, sender, &tg.SendMessageTypingAction{}); update != nil {
		t.Fatalf("received self typing: %+v", update)
	}
	if update := conn.typingUpdate(ctx, 40, actors, &tg.PeerChat{ChatID: 7}, sender, &tg.SendMessageRecordAudioAction{}); update != nil {
		t.Fatalf("received a recording as typing: %+v", update)
	}
}

func TestSetTypingSendsNativePeerAndCancelAction(t *testing.T) {
	ctx := context.Background()
	var requests []*tg.MessagesSetTypingRequest
	client, err := user.New(42, "fixture", user.Options{Client: gotd.Options{Middlewares: []gotd.Middleware{
		gotd.MiddlewareFunc(func(tg.Invoker) gotd.InvokeFunc {
			return func(_ context.Context, input bin.Encoder, output bin.Decoder) error {
				requests = append(requests, input.(*tg.MessagesSetTypingRequest))
				output.(*tg.BoolBox).Bool = &tg.BoolTrue{}
				return nil
			}
		}),
	}}})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	storage := updates.NewFileStorage(filepath.Join(t.TempDir(), "updates.json"))
	if err := storage.SetUserAccessHash(ctx, client.ID(), 42, 70); err != nil {
		t.Fatal(err)
	}
	if err := storage.SetChannelAccessHash(ctx, client.ID(), 42, 71); err != nil {
		t.Fatal(err)
	}
	provider := &Provider{connection: &connection{client: client, storage: storage}}
	for _, test := range []struct {
		chat string
		peer tg.InputPeerClass
	}{
		{"user:42", &tg.InputPeerUser{UserID: 42, AccessHash: 70}},
		{"chat:42", &tg.InputPeerChat{ChatID: 42}},
		{"channel:42", &tg.InputPeerChannel{ChannelID: 42, AccessHash: 71}},
	} {
		requests = nil
		if err := provider.SetTyping(ctx, test.chat, true); err != nil {
			t.Fatal(err)
		}
		if err := provider.SetTyping(ctx, test.chat, false); err != nil {
			t.Fatal(err)
		}
		want := []*tg.MessagesSetTypingRequest{
			{Peer: test.peer, Action: &tg.SendMessageTypingAction{}},
			{Peer: test.peer, Action: &tg.SendMessageCancelAction{}},
		}
		if !reflect.DeepEqual(requests, want) {
			t.Errorf("unexpected native typing requests for %s: %v", test.chat, requests)
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := provider.SetTyping(canceled, "chat:42", true); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled typing request returned %v", err)
	}
}
