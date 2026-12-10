package discord

import (
	"net/http"
	"testing"

	"chapp/core"
)

func TestHistoryUpgradesTextOnlyCacheInPlace(t *testing.T) {
	store, err := core.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	old := core.Message{ID: "111", ChatID: "10", SenderID: "2", Sender: "Ada", Time: 100, Unsupported: &core.UnsupportedMessage{Kind: "discord:non-text"}}
	if err := store.Apply(core.Event{Provider: "discord", Message: &old}); err != nil {
		t.Fatal(err)
	}
	p := fixtureDM(t, readyFixture, func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.RequestURI() != "/api/v10/channels/10/messages?limit=30" {
			t.Fatal(r.URL)
		}
		return response(200, `[{"id":"111","channel_id":"10","author":{"id":"2"},
        "attachments":[{"id":"300","filename":"demo.gif","content_type":"image/gif","size":6,"url":"https://cdn.discordapp.com/attachments/10/300/demo.gif?sig=secret"}],
        "reactions":[{"emoji":{"name":"👍"},"me":true,"count":2}]}]`), nil
	})
	p.live.emit = func(event core.Event) {
		if !event.History {
			t.Fatal("redelivery should be silent")
		}
		event.Provider = "discord"
		if err := store.Apply(event); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := p.loadHistory(p.live, "10"); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := store.Messages("discord", "10")
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	m := rows[0]
	if m.ID != "111" || m.Unsupported != nil || m.Media == nil || !m.Media.Animated || len(m.Reactions) != 1 || !m.Reactions[0].Mine || m.Reactions[0].Count != 2 {
		t.Fatalf("missing upgraded media/reactions: %+v", m)
	}
	chats, err := store.Chats()
	if err != nil || len(chats) != 1 || chats[0].Unread != 1 {
		t.Fatal(chats, err)
	}
}
