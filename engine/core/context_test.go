package core_test

import (
	"chapp/core"
	"chapp/core/demo"
	"fmt"
	"testing"
)

func TestMessagesAroundQuote(t *testing.T) {
	s, err := core.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	// Same-second, newest-first history is deliberately out of insertion order.
	var events []core.Event
	for i := 450; i >= 1; i-- {
		m := core.Message{ChatID: "room", ID: fmt.Sprint(i), Sequence: i, Time: 10, Text: fmt.Sprintf("body %d", i)}
		if i == 130 {
			m.ReplyTo = &core.Quote{ID: "5"}
		}
		events = append(events, core.Event{Provider: "test", Message: &m, History: i < 440})
	}
	for _, key := range []struct{ network, chat string }{{"test", "other"}, {"different", "room"}} {
		events = append(events, core.Event{Provider: key.network, Message: &core.Message{ID: "foreign", ChatID: key.chat, Text: "unrelated"}})
	}
	if err := s.SeedOnce(events); err != nil {
		t.Fatal(err)
	}
	e := core.New("demo", s, map[string]core.Provider{"test": demo.New()})
	req := core.Request{Method: "messages", Provider: "test", ChatID: "room"}
	for _, tc := range []struct {
		id          string
		first, last int
	}{{"", 251, 450}, {"130", 30, 230}, {"1", 1, 101}, {"449", 349, 450}} {
		req.MessageID = tc.id
		raw, err := e.Handle(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		rows := raw.([]core.Message)
		if len(rows) != tc.last-tc.first+1 {
			t.Fatalf("id %q: %d rows", tc.id, len(rows))
		}
		for index, m := range rows {
			if m.ID != fmt.Sprint(tc.first+index) || m.ChatID != "room" {
				t.Fatalf("unexpected row %d: %+v", index, m)
			}
			if m.ID == "130" && (m.ReplyTo == nil || m.ReplyTo.Text != "body 5") {
				t.Fatalf("missing nested quote: %+v", m)
			}
		}
	}
	req.MessageID = "foreign"
	if _, err := e.Handle(t.Context(), req); err == nil {
		t.Fatal("quote found outside this chat")
	}
	chats, err := s.Chats()
	if err != nil || chats[0].Unread != 11 {
		t.Fatalf("lookup changed read state %v %+v", err, chats)
	}
}
