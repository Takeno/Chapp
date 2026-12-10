package core

import (
	"bytes"
	"encoding/json"
	"testing"
)

const revertUnsupportedMessages = `
	DROP TRIGGER message_support_changed;
	ALTER TABLE messages DROP COLUMN unsupported_kind;
	ALTER TABLE messages DROP COLUMN unsupported_payload;
	PRAGMA user_version=6;`

func TestUnsupportedMessageSurvivesUpgradeAndRestart(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.db.Exec(revertUnsupportedMessages + `
		INSERT INTO chats(provider,id,title) VALUES ('telegram','room','Room');
		INSERT INTO messages(provider,chat,id,sender,body,ts,outgoing,unread)
		VALUES ('telegram','room','10','Ada','existing',42,0,1);`)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}

	store, err = OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("private native payload")
	m := Message{ID: "11", ChatID: "room", Sender: "Ada", SenderID: "42", NativeChatID: "native", Time: 42, Sequence: 11,
		Unsupported: &UnsupportedMessage{Kind: "messageMediaPoll", Payload: payload}}
	if err = store.Apply(Event{Provider: "telegram", Message: &m, History: true}); err != nil {
		t.Fatal(err)
	}
	// The message's sender, native order, and reply ID stay in the normal timeline.
	reply := Message{ID: "12", ChatID: "room", Text: "reply", Time: 43, Outgoing: true, ReplyTo: &Quote{ID: "11"}}
	if err = store.Apply(Event{Provider: "telegram", Message: &reply}); err != nil {
		t.Fatal(err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}

	store, err = OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var version int
	if err := store.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 7 {
		t.Fatalf("schema version = %d, err = %v", version, err)
	}
	got, err := store.Messages("telegram", "room")
	if err != nil || len(got) != 3 || got[0].Text != "existing" || got[0].Unsupported != nil ||
		got[1].ID != m.ID || got[1].Sender != m.Sender || got[1].AvatarID != m.SenderID || got[1].NativeChatID != m.NativeChatID ||
		got[1].Text != "" || got[1].Time != m.Time || got[1].Unsupported == nil || got[1].Unsupported.Kind != m.Unsupported.Kind ||
		got[1].Unsupported.Payload != nil || got[2].ReplyTo == nil || got[2].ReplyTo.Text != "Unsupported message" {
		t.Fatalf("unexpected timeline: %+v, %v", got, err)
	}
	around, err := store.messagesAround(t.Context(), "telegram", "room", "11")
	if err != nil || len(around) != 3 || around[1].Unsupported == nil || around[1].Unsupported.Kind != m.Unsupported.Kind || around[1].Unsupported.Payload != nil {
		t.Fatalf("unexpected context: %+v, %v", around, err)
	}
	var saved []byte
	err = store.db.QueryRow("SELECT unsupported_payload FROM messages WHERE provider='telegram' AND chat='room' AND id='11'").Scan(&saved)
	if err != nil || !bytes.Equal(saved, payload) {
		t.Fatal("unsupported payload was not persisted", err)
	}
	encoded, err := json.Marshal(m)
	if err != nil || !bytes.Contains(encoded, []byte(`"unsupported":{"kind":"messageMediaPoll"}`)) || bytes.Contains(encoded, []byte(`"payload"`)) {
		t.Fatalf("unexpected message serialization: %s (%v)", encoded, err)
	}
	chats, err := store.Chats()
	if err != nil || len(chats) != 1 || chats[0].Unread != 1 {
		t.Fatalf("history changed unread state: %+v (%v)", chats, err)
	}
}

func TestUnsupportedMessageUpgradesInPlaceWithoutNotifyingAgain(t *testing.T) {
	for _, tc := range []struct {
		name, preview string
		media         *Media
	}{
		{name: "text", preview: "rendered"},
		{name: "media", preview: "Sticker", media: &Media{Kind: "sticker", Ref: []byte("ref")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := OpenStore(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			engine := New("demo", store, nil)
			incoming, _, unsubscribe := engine.SubscribeIncoming()
			defer unsubscribe()
			m := Message{ID: "11", ChatID: "room", Sender: "Ada", SenderID: "42", Time: 10,
				Unsupported: &UnsupportedMessage{Kind: "future", Payload: []byte("private")}}
			event := Event{Provider: "telegram", Message: &m}
			engine.receive(event)
			engine.receive(event)
			select {
			case notice := <-incoming:
				if notice.MessageID != m.ID || notice.Sender != m.Sender || notice.Text != "Unsupported message" {
					t.Fatalf("unexpected notice: %+v", notice)
				}
			default:
				t.Fatal("missing initial notice")
			}
			before, err := store.Chats()
			if err != nil || len(before) != 1 || before[0].Preview != "Unsupported message" || before[0].Unread != 1 {
				t.Fatalf("unexpected placeholder preview: %+v (%v)", before, err)
			}
			if _, err := store.ReadThrough("telegram", "room", "11"); err != nil {
				t.Fatal(err)
			}
			supported := m
			supported.Unsupported, supported.Time, supported.Media = nil, 20, tc.media
			if tc.media == nil {
				supported.Text = tc.preview
			}
			engine.receive(Event{Provider: "telegram", Message: &supported})
			upgraded, err := store.Chats()
			if err != nil || len(upgraded) != 1 {
				t.Fatalf("failed to read upgraded chat: %+v (%v)", upgraded, err)
			}
			engine.receive(Event{Provider: "telegram", Message: &supported})
			stale := m
			stale.Text, stale.Edited = "stale", true
			engine.receive(Event{Provider: "telegram", Message: &stale})
			engine.receive(Event{Provider: "telegram", Message: &stale, EditOnly: true})
			after, err := store.Chats()
			if err != nil || len(after) != 1 || after[0].Preview != tc.preview || after[0].Unread != 0 ||
				after[0].MessageRevision <= before[0].MessageRevision || after[0].MessageRevision != upgraded[0].MessageRevision {
				t.Fatalf("unexpected upgraded preview or state: %+v (%v)", after, err)
			}
			got, err := store.Messages("telegram", "room")
			if err != nil || len(got) != 1 || got[0].ID != m.ID || got[0].Time != m.Time || got[0].Unsupported != nil ||
				got[0].Text != supported.Text || got[0].Edited || (tc.media != nil && (got[0].Media == nil || got[0].Media.Kind != "sticker")) {
				t.Fatalf("unexpected upgraded message: %+v (%v)", got, err)
			}
			var saved []byte
			err = store.db.QueryRow("SELECT unsupported_payload FROM messages WHERE provider='telegram' AND chat='room' AND id='11'").Scan(&saved)
			if err != nil || saved != nil {
				t.Fatalf("upgraded message retained %d payload bytes (%v)", len(saved), err)
			}
			select {
			case notice := <-incoming:
				t.Fatalf("duplicate notification: %+v", notice)
			default:
			}
		})
	}
}

func TestUnsupportedPayloadLimitAndOutgoingEdit(t *testing.T) {
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	engine := New("demo", store, map[string]Provider{"net": editNetwork{edit: func(Message, string) error {
		t.Fatal("unsupported message reached provider edit")
		return nil
	}}})
	m := Message{ID: "11", ChatID: "room", Outgoing: true, Text: "caption",
		Unsupported: &UnsupportedMessage{Kind: "future", Payload: make([]byte, (1<<20)+1)}}
	engine.receive(Event{Provider: "net", Message: &m, Status: &Status{State: "ready"}})
	got, err := store.message("net", "room", "11")
	if err != nil || got.Unsupported == nil || got.Unsupported.Kind != "future" || got.Text != "caption" || got.preview("net") != "caption" {
		t.Fatalf("unexpected outgoing placeholder: %+v (%v)", got, err)
	}
	var saved []byte
	err = store.db.QueryRow("SELECT unsupported_payload FROM messages WHERE provider='net' AND chat='room' AND id='11'").Scan(&saved)
	if err != nil || saved != nil {
		t.Fatalf("oversized payload saved: %d bytes (%v)", len(saved), err)
	}
	if _, err := engine.Handle(t.Context(), Request{Method: "edit", Provider: "net", ChatID: "room", MessageID: "11", Text: "edited"}); err == nil {
		t.Fatal("allowed unsupported outgoing edit")
	}
}
