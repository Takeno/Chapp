package core

import (
	"context"
	"testing"
)

type replyNetwork struct {
	Provider
	calls int
}

func (p *replyNetwork) Send(ctx context.Context, chat, text string, target *Message) (Message, error) {
	p.calls++
	if target == nil || target.ID != "source" || target.ChatID != chat || target.SenderID != "peer" || target.Text != "original" {
		panic("incorrect reply routing")
	}
	return Message{ID: "answer", Text: text, ChatID: chat, Outgoing: true, Time: 3}, nil
}

func TestReplyTargetAndRestart(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []Message{
		{ID: "source", ChatID: "room", SenderID: "peer", Sender: "Nina", Text: "original", Time: 1},
		{ID: "different", ChatID: "other", Sender: "Leo", Text: "private", Time: 2},
		{ID: "source", ChatID: "other", Sender: "Ada", Text: "unrelated", Time: 1},
	} {
		if err := store.Apply(Event{Provider: "net", Message: &m}); err != nil {
			t.Fatal(err)
		}
	}
	p := &replyNetwork{}
	engine := New("live", store, map[string]Provider{"net": p})
	engine.receive(Event{Provider: "net", Status: &Status{State: "ready"}})
	req := Request{Method: "send", Provider: "net", ChatID: "room", Text: "reply", ReplyToID: "different"}
	if _, err := engine.Handle(t.Context(), req); err == nil || p.calls != 0 {
		t.Fatal("cross-chat quote accepted")
	}
	req.ReplyToID = "source"
	if _, err := engine.Handle(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	if err := store.Apply(Event{Provider: "net", EditOnly: true, Message: &Message{ID: "answer", ChatID: "room", Outgoing: true, Text: "edited"}}); err != nil {
		t.Fatal(err)
	}
	for _, m := range []Message{
		{ID: "second", ChatID: "room", Time: 4, Text: "one more", ReplyTo: &Quote{ID: "source"}},
		{ID: "outside", ChatID: "room", Time: 5, Text: "unknown", ReplyTo: &Quote{ID: "different"}},
	} {
		if err := store.Apply(Event{Provider: "net", Message: &m}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	rows, err := store.Messages("net", "room")
	if err != nil || len(rows) != 4 || rows[0].ReplyTo != nil || rows[1].Text != "edited" {
		t.Fatalf("rows: %+v %v", rows, err)
	}
	for _, row := range rows[1:3] {
		q := row.ReplyTo
		if q == nil || q.ID != "source" || q.Sender != "Nina" || q.Text != "original" {
			t.Fatalf("bad quote %+v", q)
		}
	}
	if q := rows[3].ReplyTo; q == nil || q.Sender != "" || q.Text != "" {
		t.Fatalf("cross-chat data: %+v", q)
	}
	target, err := store.message("net", "room", "answer")
	if err != nil || target.ReplyTo == nil || target.ReplyTo.SenderID != "peer" {
		t.Fatalf("lost edit metadata: %+v %v", target, err)
	}
}
