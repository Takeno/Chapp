package core

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

type reactionNetwork struct {
	Provider
	set func(Message, string) (*ReactionUpdate, error)
}

func (n reactionNetwork) SetReaction(_ context.Context, original Message, value string) (*ReactionUpdate, error) {
	return n.set(original, value)
}

func reactionFixture(t *testing.T, dir string) *Store {
	t.Helper()
	store, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	for _, original := range []Message{
		{ChatID: "room", ID: "first", SenderID: "sender", NativeChatID: "native", Text: "first", Time: 1},
		{ChatID: "room", ID: "last", Text: "last", Outgoing: true, Time: 2},
	} {
		if err := store.Apply(Event{Provider: "net", Message: &original}); err != nil {
			t.Fatal(err)
		}
	}
	return store
}

func requireReactions(t *testing.T, store *Store, want ...Reaction) {
	t.Helper()
	rows, err := store.Messages("net", "room")
	if err != nil || len(rows) != 2 || !slices.Equal(rows[0].Reactions, want) || len(rows[1].Reactions) > 0 {
		t.Fatalf("unexpected reactions: %+v, want %+v, err: %v", rows, want, err)
	}
}

func TestActorReactionsAreScopedDurableAndSilent(t *testing.T) {
	dir := t.TempDir()
	s := reactionFixture(t, dir)
	engine := New("demo", s, nil)
	notices, _, stop := engine.SubscribeIncoming()
	defer stop()
	update := func(who, value string, ts int64) {
		t.Helper()
		engine.receive(Event{Provider: "net", Reactions: []ReactionUpdate{{ChatID: "room", MessageID: "first", ActorID: who, Mine: who == "self", Emoji: value, TimestampMS: ts}}})
	}
	update("secret-a", "❤", 5)
	update("secret-b", "❤️", 6)
	update("self", "❤️", 4)
	requireReactions(t, s, Reaction{"❤️", 3, true})
	before, _ := s.Chats()
	update("secret-a", "❤", 5)
	update("secret-a", "😂", 3)
	update("secret-b", "not emoji", 7)
	update("", "🎉", 9)
	rows, _ := s.Chats()
	if !slices.EqualFunc(before, rows, func(a, b ChatRow) bool { return a.MessageRevision == b.MessageRevision }) {
		t.Fatal("replay advanced revision")
	}
	update("secret-a", "👍🏾", 8)
	update("self", "", 9)
	update("secret-b", "", 10)
	requireReactions(t, s, Reaction{"👍🏾", 1, false})
	for _, ev := range []Event{
		{Provider: "other", Reactions: []ReactionUpdate{{ChatID: "room", MessageID: "first", Mine: true, Emoji: "😆"}}},
		{Provider: "net", Reactions: []ReactionUpdate{{ChatID: "elsewhere", MessageID: "first", Mine: true, Emoji: "😆"}}},
	} {
		engine.receive(ev)
	}
	rows, _ = s.Chats()
	if len(rows) != 1 || rows[0].Time != 2 || rows[0].Preview != "last" || rows[0].Unread != 1 || len(notices) > 0 || rows[0].MessageRevision <= before[0].MessageRevision {
		t.Fatal(rows, len(notices))
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if err := reopened.Apply(Event{Provider: "net", History: true, Reactions: []ReactionUpdate{{ChatID: "room", MessageID: "first", ActorID: "secret-b", Emoji: "😂", TimestampMS: 7}}}); err != nil {
		t.Fatal(err)
	}
	requireReactions(t, reopened, Reaction{"👍🏾", 1, false})
	history, err := reopened.messagesAround(t.Context(), "net", "room", "first")
	if err != nil || len(history) != 2 || len(history[0].Reactions) != 1 {
		t.Fatal(history, err)
	}
	raw, _ := json.Marshal(history)
	if strings.Contains(string(raw), "secret-") || strings.Contains(string(raw), "ActorID") {
		t.Fatalf("private metadata leaked: %s", raw)
	}
}

func TestSnapshotReactionsReplaceWithoutRevertingLiveState(t *testing.T) {
	s := reactionFixture(t, t.TempDir())
	change := func(summary []Reaction, keepMine bool, asOf time.Time) {
		t.Helper()
		if err := s.Apply(Event{Provider: "net", Reactions: []ReactionUpdate{{ChatID: "room", MessageID: "first", Summary: summary, KeepMine: keepMine, AsOf: asOf}}}); err != nil {
			t.Fatal(err)
		}
	}
	started := time.Now()
	change([]Reaction{{"❤", 2, true}}, false, time.Time{})
	change([]Reaction{{"❤️", 5, false}}, true, time.Time{})
	change([]Reaction{}, false, started)
	requireReactions(t, s, Reaction{"❤️", 5, true})
	change([]Reaction{{"👍", 2, false}}, true, time.Time{})
	requireReactions(t, s, Reaction{"👍", 2, false})
	change([]Reaction{}, false, time.Time{})
	requireReactions(t, s)
}

func TestReactValidatesConfirmsAndReplacesOwnSelection(t *testing.T) {
	s := reactionFixture(t, t.TempDir())
	var calls []string
	net := reactionNetwork{set: func(m Message, value string) (*ReactionUpdate, error) {
		calls = append(calls, value)
		if m.ID != "first" || m.ChatID != "room" || m.SenderID != "sender" || m.NativeChatID != "native" {
			t.Fatal("wrong route", m)
		}
		if value == "😡" {
			return nil, errors.New("rejected")
		}
		return nil, nil
	}}
	e := New("live", s, map[string]Provider{"net": net})
	req := Request{Method: "react", Provider: "net", ChatID: "room", MessageID: "first"}
	react := func(value string) error {
		req.Emoji = &value
		_, err := e.Handle(t.Context(), req)
		return err
	}
	if react("❤️") == nil {
		t.Fatal("sent while offline")
	}
	e.receive(Event{Provider: "net", Status: &Status{State: "ready"}})
	req.Emoji = nil
	if _, err := e.Handle(t.Context(), req); err == nil {
		t.Fatal("missing emoji removed a reaction")
	}
	for _, value := range []string{" ", "abc", "😆😆", "🏾", "⭐️\n"} {
		if react(value) == nil {
			t.Fatal("accepted invalid emoji", value)
		}
	}
	req.MessageID = "unknown"
	if react("❤") == nil || len(calls) > 0 {
		t.Fatal(calls)
	}
	req.MessageID = "first"
	e.receive(Event{Provider: "net", Reactions: []ReactionUpdate{{ChatID: "room", MessageID: "first", Summary: []Reaction{{"❤️", 1, false}}}}})
	if err := react("❤"); err != nil {
		t.Fatal(err)
	}
	if err := react("❤️"); err != nil {
		t.Fatal(err)
	}
	requireReactions(t, s, Reaction{"❤️", 2, true})
	if react("😡") == nil {
		t.Fatal("ignored provider failure")
	}
	requireReactions(t, s, Reaction{"❤️", 2, true})
	if err := react("👩🏽‍💻"); err != nil {
		t.Fatal(err)
	}
	requireReactions(t, s, Reaction{"❤️", 1, false}, Reaction{"👩🏽‍💻", 1, true})
	if err := react(""); err != nil {
		t.Fatal(err)
	}
	requireReactions(t, s, Reaction{"❤️", 1, false})
	if !slices.Equal(calls, []string{"❤️", "😡", "👩🏽‍💻", ""}) {
		t.Fatal(calls)
	}
}

func TestReactionActorAliasCollapsesDuplicateIdentities(t *testing.T) {
	s := reactionFixture(t, t.TempDir())
	apply := func(actor, alias, emoji string, at int64) {
		t.Helper()
		if err := s.Apply(Event{Provider: "net", Reactions: []ReactionUpdate{{ChatID: "room", MessageID: "first", ActorID: actor, ActorAlias: alias, Emoji: emoji, TimestampMS: at}}}); err != nil {
			t.Fatal(err)
		}
	}
	apply("a", "", "🔥", 3)
	apply("b", "", "👍", 1)
	apply("b", "a", "👍", 2)
	requireReactions(t, s, Reaction{"🔥", 1, false})
	apply("b", "a", "", 4)
	requireReactions(t, s)
}

type refreshNetwork struct {
	Provider
	calls [][]string
}

func (n *refreshNetwork) RefreshReactions(ctx context.Context, chat string, ids []string) error {
	if chat != "room" {
		return errors.New("wrong conversation")
	}
	n.calls = append(n.calls, ids)
	return ctx.Err()
}

func TestReactionRefreshIsScopedAndThrottled(t *testing.T) {
	s := reactionFixture(t, t.TempDir())
	p := &refreshNetwork{}
	e := New("live", s, map[string]Provider{"net": p})
	e.receive(Event{Provider: "net", Status: &Status{State: "ready"}})
	refresh := func(ids ...string) error {
		_, err := e.Handle(t.Context(), Request{Method: "refreshReactions", Provider: "net", ChatID: "room", MessageIDs: ids})
		return err
	}
	for _, ids := range [][]string{nil, {"unknown"}, {"first", "first"}, make([]string, 101)} {
		if refresh(ids...) == nil {
			t.Fatal("invalid refresh", ids)
		}
	}
	for range 2 {
		if err := refresh("first", "last"); err != nil {
			t.Fatal(err)
		}
	}
	if len(p.calls) != 1 || !slices.Equal(p.calls[0], []string{"first", "last"}) {
		t.Fatal(p.calls)
	}
}

func TestReactionBeforeOriginalHasNoPhantomMessage(t *testing.T) {
	s := reactionFixture(t, t.TempDir())
	e := New("demo", s, nil)
	arrivals, _, stop := e.SubscribeIncoming()
	defer stop()
	asOf := time.Now()
	e.receive(Event{Provider: "net", Reactions: []ReactionUpdate{
		{ChatID: "room", MessageID: "future", Summary: []Reaction{{"👍", 2, false}}},
		{ChatID: "room", MessageID: "future", Summary: []Reaction{{"😃", 4, false}}},
	}})
	requireReactions(t, s)
	m := &Message{ChatID: "room", ID: "future", Outgoing: true, Time: 3, Media: &Media{Kind: "image", Name: "photo.png"}}
	e.receive(Event{Provider: "net", History: true, Message: m, Reactions: []ReactionUpdate{
		{ChatID: "room", MessageID: m.ID, Summary: []Reaction{}, AsOf: asOf},
	}})
	stored, err := s.message("net", "room", "future")
	if err != nil || !slices.Equal(stored.Reactions, []Reaction{{"😃", 4, false}}) || len(arrivals) != 0 {
		t.Fatal(stored, err)
	}
}

func TestConfirmedReactionDoesNotDoubleCountEcho(t *testing.T) {
	s := reactionFixture(t, t.TempDir())
	var e *Engine
	net := reactionNetwork{set: func(m Message, value string) (*ReactionUpdate, error) {
		u := ReactionUpdate{ChatID: m.ChatID, MessageID: m.ID, Summary: []Reaction{{value, 3, true}}}
		e.receive(Event{Provider: "net", Reactions: []ReactionUpdate{u}})
		return &u, nil
	}}
	e = New("live", s, map[string]Provider{"net": net})
	e.receive(Event{Provider: "net", Status: &Status{State: "ready"}})
	value := "👍"
	before, _ := s.Chats()
	if _, err := e.Handle(t.Context(), Request{Method: "react", Provider: "net", ChatID: "room", MessageID: "first", Emoji: &value}); err != nil {
		t.Fatal(err)
	}
	requireReactions(t, s, Reaction{"👍", 3, true})
	after, _ := s.Chats()
	if after[0].MessageRevision != before[0].MessageRevision+1 {
		t.Fatal(before, after)
	}
}
