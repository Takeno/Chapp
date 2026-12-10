package core

import (
	"context"
	"errors"
	"testing"
)

type editNetwork struct {
	Provider
	edit func(Message, string) error
}

func (n editNetwork) Edit(_ context.Context, original Message, text string) error {
	return n.edit(original, text)
}

func TestEditOnlyOwnMessageAfterConfirmation(t *testing.T) {
	s, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, m := range []Message{
		{ChatID: "room", ID: "1", Text: "before", Outgoing: true, NativeChatID: "native", Time: 10},
		{ChatID: "room", ID: "2", Text: "other", Time: 12},
	} {
		if err := s.Apply(Event{Provider: "net", Message: &m}); err != nil {
			t.Fatal(err)
		}
	}
	calls := 0
	p := editNetwork{edit: func(original Message, text string) error {
		calls++
		if original.ID != "1" || original.NativeChatID != "native" || original.Time != 10 || !original.Outgoing || text != "after" {
			t.Fatalf("bad edit: %+v", original)
		}
		if calls == 1 {
			return errors.New("denied")
		}
		return nil
	}}
	e := New("live", s, map[string]Provider{"net": p})
	e.receive(Event{Provider: "net", Status: &Status{State: "ready"}})
	request := Request{Method: "edit", Provider: "net", ChatID: "room", Text: "after"}
	for _, id := range []string{"", "no-such-id", "2", "1"} {
		request.MessageID = id
		if _, err := e.Handle(t.Context(), request); err == nil {
			t.Fatal("unexpected edit", id)
		}
	}
	before, _ := s.Chats()
	msgs, _ := s.Messages("net", "room")
	if calls != 1 || msgs[0].Text != "before" || msgs[0].Edited {
		t.Fatal("unconfirmed change")
	}
	if _, err := e.Handle(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	// An older backfill racing a live update must not revert the accepted edit.
	stale := Message{ChatID: "room", ID: "1", Text: "stale", Outgoing: true, Edited: true, Time: 10}
	if err := s.Apply(Event{Provider: "net", Message: &stale, History: true}); err != nil {
		t.Fatal(err)
	}
	after, _ := s.Chats()
	msgs, _ = s.Messages("net", "room")
	if len(msgs) != 2 || msgs[0].ID != "1" || !msgs[0].Edited || msgs[0].Text != "after" || msgs[0].Time != 10 || after[0].MessageRevision == before[0].MessageRevision || after[0].Unread != 1 || after[0].Preview != "other" {
		t.Fatalf("bad edit: %+v %+v", msgs, after)
	}
	for _, id := range []string{"1", "2", "unknown"} {
		if err := s.Apply(Event{Provider: "net", EditOnly: true, Message: &Message{ChatID: "room", ID: id, Edited: true, Text: "changed", Time: 90}}); err != nil {
			t.Fatal(err)
		}
	}
	msgs, _ = s.Messages("net", "room")
	if len(msgs) != 2 || msgs[0].Text != "after" || !msgs[1].Edited || msgs[1].Time != 12 || msgs[1].Text != "changed" {
		t.Fatalf("bad inbound edit: %+v", msgs)
	}
}
