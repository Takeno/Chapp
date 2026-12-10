package core

import (
	"context"
	"errors"
	"math"
	"slices"
	"testing"
	"time"
)

type chatSettingsNetwork struct {
	Provider
	writeMute func(string, int64) error
}

func (p chatSettingsNetwork) SetMute(_ context.Context, chatID string, until int64) error {
	return p.writeMute(chatID, until)
}

func TestChatSettingsPersistAndKeepProviderScope(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.Close() }()

	writeErr := errors.New("provider rejected mute")
	var writes []MuteUpdate
	p := chatSettingsNetwork{writeMute: func(id string, until int64) error {
		writes = append(writes, MuteUpdate{ChatID: id, Until: until})
		return writeErr
	}}
	e := New("live", s, map[string]Provider{"first": p, "second": p})
	for _, name := range []string{"first", "second"} {
		if err := s.BindAccount(name, "account"); err != nil {
			t.Fatal(err)
		}
		e.receive(Event{Provider: name, Chat: &Chat{ID: "room", Title: "Room"}})
	}

	pin, indefinite := true, int64(-1)
	req := Request{Method: "setPinned", Provider: "first", ChatID: "room", Active: &pin}
	if _, err := e.Handle(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	req.Method, req.MutedUntil = "setMute", &indefinite
	if _, err := e.Handle(t.Context(), req); err == nil || len(writes) != 0 {
		t.Fatalf("offline mute reached provider: %v, %v", err, writes)
	}
	e.receive(Event{Provider: "first", Status: &Status{State: "ready"}})
	if _, err := e.Handle(t.Context(), req); !errors.Is(err, writeErr) {
		t.Fatalf("provider rejection was lost: %v", err)
	}
	rows, err := s.Chats()
	if err != nil || len(rows) != 2 || rows[0].MutedUntil != 0 || !rows[0].Pinned {
		t.Fatalf("failed write changed settings: %+v, %v", rows, err)
	}
	writeErr = nil
	if _, err := e.Handle(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	if len(writes) != 2 || writes[1] != (MuteUpdate{ChatID: "room", Until: indefinite}) {
		t.Fatalf("incorrect provider write: %v", writes)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.BindAccount("first", "different"); err == nil {
		t.Fatal("account change accepted into another account's cache")
	}
	rows, err = s.Chats()
	if err != nil || len(rows) != 2 || rows[0].Provider != "first" || rows[0].MutedUntil != indefinite || !rows[0].Pinned ||
		rows[1].Provider != "second" || rows[1].MutedUntil != 0 || rows[1].Pinned {
		t.Fatalf("settings did not survive restart or crossed providers: %+v, %v", rows, err)
	}
	e = New("live", s, map[string]Provider{"first": p})
	pin, indefinite = false, 0
	req.Method = "setPinned"
	if _, err := e.Handle(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	e.receive(Event{Provider: "first", Status: &Status{State: "ready"}})
	req.Method = "setMute"
	if _, err := e.Handle(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	rows, err = s.Chats()
	if err != nil || len(rows) != 2 || rows[0].MutedUntil != 0 || rows[0].Pinned {
		t.Fatalf("unpin/unmute did not clear settings: %+v, %v", rows, err)
	}
}

func TestChatSettingsRejectInvalidRequests(t *testing.T) {
	s, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p := chatSettingsNetwork{writeMute: func(id string, until int64) error {
		t.Fatalf("invalid request reached the provider: %s %d", id, until)
		return nil
	}}
	e := New("demo", s, map[string]Provider{"test": p})
	e.receive(Event{Provider: "test", Chat: &Chat{ID: "known", Title: "Known"}, Status: &Status{State: "ready"}})
	pin, indefinite := true, int64(-1)
	negative, expired := int64(-2), time.Now().Add(-time.Hour).Unix()
	reserved, tooLarge := int64(math.MaxInt32), int64(math.MaxInt32)+1
	for _, req := range []Request{
		{Method: "setPinned", ChatID: "unknown", Active: &pin},
		{Method: "setPinned", ChatID: "known"},
		{Method: "setMute", ChatID: "unknown", MutedUntil: &indefinite},
		{Method: "setMute", ChatID: "known"},
		{Method: "setMute", ChatID: "known", MutedUntil: &negative},
		{Method: "setMute", ChatID: "known", MutedUntil: &expired},
		{Method: "setMute", ChatID: "known", MutedUntil: &reserved},
		{Method: "setMute", ChatID: "known", MutedUntil: &tooLarge},
	} {
		req.Provider = "test"
		if _, err := e.Handle(t.Context(), req); err == nil {
			t.Fatalf("invalid request accepted: %+v", req)
		}
	}
}

func TestMutedIncomingStillUpdatesUnreadAndExpires(t *testing.T) {
	s, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	e := New("demo", s, nil)
	incoming, _, stop := e.SubscribeIncoming()
	defer stop()
	const name = "test"
	e.receive(Event{Provider: name, Mute: &MuteUpdate{ChatID: "room", Until: -1}})
	rows, err := s.Chats()
	if err != nil || len(rows) != 0 {
		t.Fatalf("standalone mute created a chat: %+v, %v", rows, err)
	}
	e.receive(Event{Provider: name, Message: &Message{ID: "muted", ChatID: "room"}})
	// Reset the mute so the combined event must apply its setting before alerting.
	e.receive(Event{Provider: name, Mute: &MuteUpdate{ChatID: "room", Until: 0}})
	e.receive(Event{Provider: name,
		Mute:    &MuteUpdate{ChatID: "room", Until: time.Now().Add(time.Hour).Unix()},
		Message: &Message{ID: "snoozed", ChatID: "room"}})
	select {
	case got := <-incoming:
		t.Fatalf("muted message sent an alert: %+v", got)
	default:
	}
	rows, err = s.Chats()
	if err != nil || len(rows) != 1 || rows[0].Unread != 2 || rows[0].MutedUntil <= time.Now().Unix() {
		t.Fatalf("muted messages did not update the inbox: %+v, %v", rows, err)
	}
	// Advance the persisted deadline directly to simulate time passing
	// without sleeping or delivering an extra provider event.
	if _, err := s.db.Exec("UPDATE chat_mutes SET muted_until=unixepoch()-1"); err != nil {
		t.Fatal(err)
	}
	e.receive(Event{Provider: name, Message: &Message{ID: "after-expiry", ChatID: "room"}})
	select {
	case got := <-incoming:
		if got.MessageID != "after-expiry" {
			t.Fatalf("wrong alert after expiry: %+v", got)
		}
	default:
		t.Fatal("snooze continued to suppress alerts after its deadline")
	}
	rows, err = s.Chats()
	if err != nil || len(rows) != 1 || rows[0].Unread != 3 || rows[0].MutedUntil != 0 {
		t.Fatalf("expired snooze remained visible: %+v, %v", rows, err)
	}
}

type chatSyncNetwork struct {
	Provider
	cached []string
	ready  chan []string
}

func (p *chatSyncNetwork) SetCachedChats(chatIDs []string) { p.cached = chatIDs }

func (p *chatSyncNetwork) Run(ctx context.Context, emit func(Event)) error {
	emit(Event{Mute: &MuteUpdate{ChatID: "known", Until: -1}})
	emit(Event{AccountID: "account", Status: &Status{State: "ready"}})
	emit(Event{Mute: &MuteUpdate{ChatID: "later", Until: -1}})
	p.ready <- p.cached
	<-ctx.Done()
	return nil
}

func TestMuteSyncOnlyUsesScopedChatsAfterBinding(t *testing.T) {
	s, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const name = "test"
	for provider, id := range map[string]string{name: "known", "other": "foreign"} {
		if err := s.Apply(Event{Provider: provider, Chat: &Chat{ID: id, Title: id}}); err != nil {
			t.Fatal(err)
		}
	}
	p := &chatSyncNetwork{ready: make(chan []string, 1)}
	e := New("live", s, map[string]Provider{name: p})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	e.Start(ctx)
	defer func() { cancel(); e.Wait() }()
	select {
	case cached := <-p.ready:
		if !slices.Equal(cached, []string{"known"}) {
			t.Fatalf("provider received incorrect cached conversations: %+v", cached)
		}
	case <-ctx.Done():
		t.Fatal("provider did not start")
	}
	e.receive(Event{Provider: name, Chat: &Chat{ID: "later", Title: "later"}})
	rows, err := s.Chats()
	if err != nil || len(rows) != 3 || rows[1].ID != "known" || rows[1].MutedUntil != 0 ||
		rows[2].ID != "later" || rows[2].MutedUntil != -1 {
		t.Fatalf("live mute did not honor account binding: %+v, %v", rows, err)
	}
}

func TestMuteAcknowledgementKeepsConcurrentNativeUpdate(t *testing.T) {
	s, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const name = "test"
	var e *Engine
	p := chatSettingsNetwork{writeMute: func(id string, _ int64) error {
		e.receive(Event{Provider: name, Mute: &MuteUpdate{ChatID: id, Until: 0}})
		return nil
	}}
	e = New("demo", s, map[string]Provider{name: p})
	e.receive(Event{Provider: name, Chat: &Chat{ID: "room", Title: "Room"}, Status: &Status{State: "ready"}})
	value := int64(-1)
	if _, err := e.Handle(t.Context(), Request{Method: "setMute", Provider: name, ChatID: "room", MutedUntil: &value}); err != nil {
		t.Fatal(err)
	}
	rows, err := s.Chats()
	if err != nil || len(rows) != 1 || rows[0].MutedUntil != 0 {
		t.Fatalf("acknowledgement overwrote the native update: %+v, %v", rows, err)
	}
}
