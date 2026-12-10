package core

import (
	"context"
	"testing"
)

type stickerNetwork struct {
	Provider
	sent int
}

func (s *stickerNetwork) SendSticker(_ context.Context, original Message) (Message, error) {
	if original.ID != "one" || original.ChatID != "room" || string(original.Media.Ref) != "private" {
		panic("invalid source")
	}
	s.sent++
	return Message{ID: "two", ChatID: original.ChatID, Time: 200, Outgoing: true, Media: original.Media}, nil
}

func TestSendStickerUsesStoredReferenceInSameChat(t *testing.T) {
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	network := &stickerNetwork{}
	e := New("live", store, map[string]Provider{"discord": network})
	e.receive(Event{Provider: "discord", Status: &Status{State: "ready"}})
	for _, m := range []Message{
		{ID: "one", ChatID: "room", Time: 100, Media: &Media{Kind: "sticker", Name: "a.png", MIME: "image/png", Ref: []byte("private")}},
		{ID: "other", ChatID: "room", Time: 101, Text: "text"},
		{ID: "other", ChatID: "elsewhere", Time: 102, Text: "text"},
	} {
		e.receive(Event{Provider: "discord", Message: &m})
	}
	req := Request{Provider: "discord", ChatID: "room", Method: "sendSticker", MessageID: "one"}
	invalid := []Request{req, req, req, req}
	invalid[0].ChatID = "elsewhere"
	invalid[1].MessageID = "other"
	invalid[2].Text = "ignored"
	invalid[3].ReplyToID = "other"
	for _, bad := range invalid {
		if _, err := e.Handle(t.Context(), bad); err == nil || network.sent != 0 {
			t.Fatal("unexpected sticker send", bad)
		}
	}
	if _, err := e.Handle(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	saved, err := store.message("discord", "room", "two")
	if err != nil || network.sent != 1 || saved.Media == nil || saved.Media.Kind != "sticker" || !saved.Outgoing {
		t.Fatal(saved, err)
	}
}
