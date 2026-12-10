package core_test

import (
	"context"
	"testing"
	"time"

	"chapp/core"
)

type recoveryNetwork struct {
	*testNetwork
	deliver func(core.Event)
	calls   int
}

func (p *recoveryNetwork) RecoverSticker(_ context.Context, chat, id string) error {
	p.calls++
	p.deliver(core.Event{History: true, Message: &core.Message{ChatID: chat, ID: id, Time: 100,
		Media: &core.Media{Kind: "sticker", MIME: "image/webp", Ref: []byte("ref")}}})
	return nil
}

func TestRecoverMissingSticker(t *testing.T) {
	store, err := core.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	p := &recoveryNetwork{testNetwork: &testNetwork{emit: make(chan func(core.Event), 1)}}
	engine := core.New("live", store, map[string]core.Provider{"network": p})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	engine.Start(ctx)
	defer func() { cancel(); engine.Wait() }()
	select {
	case p.deliver = <-p.emit:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	p.deliver(core.Event{Chat: &core.Chat{ID: "room", Title: "Room"}})
	incoming, _, unsubscribe := engine.SubscribeIncoming()
	defer unsubscribe()
	req := core.Request{Method: "recoverSticker", Provider: "network", ChatID: "room"}
	if _, err := engine.Handle(ctx, req); err == nil {
		t.Fatal("accepted empty message ID")
	}
	req.MessageID = "missing"
	for range 2 {
		if _, err := engine.Handle(ctx, req); err != nil {
			t.Fatal(err)
		}
	}
	p.deliver(core.Event{History: true, Message: &core.Message{ChatID: "room", ID: "placeholder", Time: 90,
		Unsupported: &core.UnsupportedMessage{Kind: "stickerMessage"}}})
	req.MessageID = "placeholder"
	for range 2 {
		if _, err := engine.Handle(ctx, req); err != nil {
			t.Fatal(err)
		}
	}
	p.deliver(core.Event{History: true, Message: &core.Message{ChatID: "room", ID: "text", Time: 80, Text: "regular message"}})
	req.MessageID = "text"
	if _, err := engine.Handle(ctx, req); err == nil {
		t.Fatal("attempted to recover an ordinary message as a sticker")
	}
	rows, err := store.Messages("network", "room")
	if err != nil || len(rows) != 3 || rows[1].ID != "placeholder" || rows[1].Time != 90 || rows[1].Unsupported != nil ||
		rows[1].Media == nil || rows[1].Media.Kind != "sticker" {
		t.Fatalf("unexpected recovered message: %+v, error %v", rows, err)
	}
	chats, err := store.Chats()
	if err != nil || len(chats) != 1 || chats[0].Unread != 0 || chats[0].Preview != "Sticker" || p.calls != 2 {
		t.Fatalf("unexpected history: %+v, calls %d, error %v", chats, p.calls, err)
	}
	select {
	case <-incoming:
		t.Fatal("notified for recovered sticker")
	default:
	}
}
