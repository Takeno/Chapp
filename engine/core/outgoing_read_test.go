package core_test

import (
	"chapp/core"
	"chapp/core/demo"
	"fmt"
	"testing"
)

func TestOutgoingReadMarkers(t *testing.T) {
	dir := t.TempDir()
	store, err := core.OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	apply := func(event core.Event) {
		t.Helper()
		if err := store.Apply(event); err != nil {
			t.Fatal(err)
		}
	}
	read := func(ts int64, ids ...string) {
		apply(core.Event{Provider: "telegram", Read: &core.OutgoingRead{ChatID: "chat", MessageIDs: ids, ReadAt: ts}})
	}
	check := func(sent, seen string, at int64) {
		t.Helper()
		rows, err := store.Messages("telegram", "chat")
		if err != nil || len(rows) == 0 {
			t.Fatal(rows, err)
		}
		for _, m := range rows {
			want := int64(0)
			if seen == m.ID {
				want = at
			}
			if m.LastSent != (sent == m.ID) || m.LastReadAt != want {
				t.Fatalf("markers sent %q, read %q at %d: %+v", sent, seen, at, m)
			}
		}
	}
	read(110, "1")
	for _, network := range []string{"telegram", "whatsapp"} {
		for _, i := range []int{3, 2, 1, 4} {
			apply(core.Event{Provider: network, Message: &core.Message{ID: fmt.Sprint(i), ChatID: "chat", Sequence: i, Time: 100, Outgoing: i != 4, Text: "sample"}})
		}
	}
	check("3", "1", 110)
	before, err := store.Chats()
	if err != nil || len(before) != 2 {
		t.Fatal(before, err)
	}
	read(-1, "2")
	check("3", "2", -1)
	read(115, "2", "4")
	read(170, "1", "2")
	read(-1, "2")
	check("3", "2", 115)
	read(125, "3")
	check("3", "3", 125)
	after, err := store.Chats()
	if err != nil || len(after) != 2 {
		t.Fatal(after, err)
	}
	for i, c := range after {
		if c.Unread != 1 || (c.Provider == "telegram" && c.MessageRevision <= before[i].MessageRevision) {
			t.Fatal(c)
		}
	}
	others, err := store.Messages("whatsapp", "chat")
	if err != nil || len(others) != 4 || others[0].LastReadAt != 0 || others[2].LastReadAt != 0 {
		t.Fatal(others, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = core.OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	check("3", "3", 125)
	// Anchoring a historical page must not promote its last outgoing message.
	for i := 5; i <= 120; i++ {
		apply(core.Event{Provider: "telegram", Message: &core.Message{ID: fmt.Sprint(i), ChatID: "chat", Sequence: i, Time: 100, Outgoing: true, Text: "sample"}})
	}
	read(180, "120")
	engine := core.New("demo", store, map[string]core.Provider{"telegram": demo.New()})
	result, err := engine.Handle(t.Context(), core.Request{Method: "messages", Provider: "telegram", ChatID: "chat", MessageID: "1"})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range result.([]core.Message) {
		if m.LastSent || m.LastReadAt != 0 {
			t.Fatal(m)
		}
	}
}
