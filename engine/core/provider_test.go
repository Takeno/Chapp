package core_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"chapp/core"
)

// These assignments must still compile if a new adapter only advertises Provider.
var (
	_ core.TypingProvider   = (core.Provider)(nil)
	_ core.ReadProvider     = (core.Provider)(nil)
	_ core.ReactionProvider = (core.Provider)(nil)
	_ core.MuteProvider     = (core.Provider)(nil)
)

// Use an unfamiliar network name to exercise the full engine without a real account.
type testNetwork struct {
	emit   chan func(core.Event)
	typing []bool
	reads  chan []core.Message
}

func (p *testNetwork) Run(ctx context.Context, emit func(core.Event)) error {
	emit(core.Event{AccountID: "fixture", Status: &core.Status{State: "ready"}})
	p.emit <- emit
	<-ctx.Done()
	return nil
}
func (*testNetwork) Send(context.Context, string, string, *core.Message) (core.Message, error) {
	panic("unexpected send")
}
func (*testNetwork) Edit(context.Context, core.Message, string) error { panic("unexpected edit") }
func (*testNetwork) SetReaction(context.Context, core.Message, string) (*core.ReactionUpdate, error) {
	panic("unexpected reaction")
}
func (*testNetwork) Auth(context.Context, string) error { panic("unexpected auth") }
func (*testNetwork) SetMute(context.Context, string, int64) error {
	panic("unexpected mute change")
}
func (p *testNetwork) SetTyping(ctx context.Context, id string, active bool) error {
	if id != "room" {
		return errors.New("incorrect typing route")
	}
	p.typing = append(p.typing, active)
	return ctx.Err()
}
func (p *testNetwork) MarkRead(ctx context.Context, id string, batch []core.Message) error {
	if id != "room" {
		return errors.New("incorrect read route")
	}
	select {
	case p.reads <- batch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestNewNetworkActivity(t *testing.T) {
	const network = "another-network"
	store, err := core.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	p := &testNetwork{emit: make(chan func(core.Event), 1), reads: make(chan []core.Message, 1)}
	engine := core.New("live", store, map[string]core.Provider{network: p})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	engine.Start(ctx)
	defer func() { cancel(); engine.Wait() }()
	var emit func(core.Event)
	select {
	case emit = <-p.emit:
	case <-ctx.Done():
		t.Fatal("network did not start")
	}
	emit(core.Event{Chat: &core.Chat{ID: "room", Title: "New room"}})
	snapshot := func() core.ChatRow {
		t.Helper()
		result, err := engine.Handle(ctx, core.Request{Method: "snapshot"})
		if err != nil {
			t.Fatal(err)
		}
		chats := result.(core.Snapshot).Chats
		if len(chats) != 1 {
			t.Fatalf("unexpected chats: %v", chats)
		}
		return chats[0]
	}
	for _, active := range []bool{true, false} {
		if _, err := engine.Handle(ctx, core.Request{Method: "typing", Provider: network, ChatID: "room", Active: &active}); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(p.typing, []bool{true, false}) {
		t.Fatalf("outgoing typing: %v", p.typing)
	}
	emit(core.Event{Typing: &core.Typing{ChatID: "room", SenderID: "peer", Sender: "Lia", Active: true}})
	if !slices.Equal(snapshot().Typing, []string{"Lia"}) {
		t.Fatal("missing incoming typing")
	}
	for _, id := range []string{"visible", "later"} {
		emit(core.Event{Message: &core.Message{ChatID: "room", ID: id, SenderID: "peer", Time: 42}})
	}
	if row := snapshot(); len(row.Typing) != 0 || row.Unread != 2 {
		t.Fatalf("on message: %+v", row)
	}
	read := core.Request{Method: "read", Provider: network, ChatID: "room"}
	if _, err := engine.Handle(ctx, read); err == nil {
		t.Fatal("read accepted without a visible message")
	}
	changed, unsubscribe := engine.Subscribe()
	defer unsubscribe()
	read.ThroughID = "visible"
	if _, err := engine.Handle(ctx, read); err != nil {
		t.Fatal(err)
	}
	select {
	case batch := <-p.reads:
		if len(batch) != 1 || batch[0].ID != "visible" || batch[0].SenderID != "peer" {
			t.Fatalf("receipt: %+v", batch)
		}
	case <-ctx.Done():
		t.Fatal("read never reached the network")
	}
	for snapshot().ReadPending {
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal("receipt remained pending")
		}
	}
	if row := snapshot(); row.Unread != 1 {
		t.Fatalf("read beyond visible message: %+v", row)
	}
}

type restrictedNetwork struct {
	*testNetwork
	allowed bool
}

func (p *restrictedNetwork) AllowsChat(id string) bool { return p.allowed && id == "room" }

func TestChatAccessAlsoGuardsCache(t *testing.T) {
	store, err := core.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Apply(core.Event{Provider: "restricted", Chat: &core.Chat{ID: "room", Title: "Friend"}}); err != nil {
		t.Fatal(err)
	}
	p := &restrictedNetwork{testNetwork: &testNetwork{}}
	engine := core.New("live", store, map[string]core.Provider{"restricted": p})
	for _, allowed := range []bool{false, true, false} {
		p.allowed = allowed
		result, err := engine.Handle(t.Context(), core.Request{Method: "snapshot"})
		if err != nil || (len(result.(core.Snapshot).Chats) == 1) != allowed {
			t.Fatalf("access=%v snapshot=%v err=%v", allowed, result, err)
		}
		_, err = engine.Handle(t.Context(), core.Request{Method: "messages", Provider: "restricted", ChatID: "room"})
		if (err == nil) != allowed {
			t.Fatalf("access=%v messages error=%v", allowed, err)
		}
	}
}
