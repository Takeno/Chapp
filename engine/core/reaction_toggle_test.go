package core

import (
	"context"
	"slices"
	"testing"
	"time"
)

type toggleReactionNetwork struct {
	Provider
	toggle func(Message, string, bool) (*ReactionUpdate, error)
}

func (n toggleReactionNetwork) ToggleReaction(_ context.Context, m Message, value string, remove bool) (*ReactionUpdate, error) {
	return n.toggle(m, value, remove)
}

func TestReactTogglesOnlyTargetEmoji(t *testing.T) {
	s := reactionFixture(t, t.TempDir())
	calls := 0
	p := toggleReactionNetwork{toggle: func(m Message, value string, remove bool) (*ReactionUpdate, error) {
		calls++
		if m.ID != "first" || value != "❤️" {
			t.Fatalf("wrong reaction target: %s %q", m.ID, value)
		}
		count := 2
		if remove {
			count = 1
		}
		return &ReactionUpdate{ChatID: m.ChatID, MessageID: m.ID, Summary: []Reaction{
			{"❤️", count, !remove}, {"👍", 1, true},
		}}, nil
	}}
	e := New("live", s, map[string]Provider{"net": p})
	e.receive(Event{Provider: "net", Status: &Status{State: "ready"}})
	emoji := "❤"
	remove := false
	req := Request{Method: "react", Provider: "net", ChatID: "room", MessageID: "first", Emoji: &emoji, RemoveReaction: &remove}
	if _, err := e.Handle(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	requireReactions(t, s, Reaction{"❤️", 2, true}, Reaction{"👍", 1, true})
	remove = true
	if _, err := e.Handle(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	requireReactions(t, s, Reaction{"❤️", 1, false}, Reaction{"👍", 1, true})
	emoji = ""
	if _, err := e.Handle(t.Context(), req); err == nil || calls != 2 {
		t.Fatalf("accepted removal without target emoji, calls=%d, err=%v", calls, err)
	}
}

func TestLiveTimestampedSnapshotBeforeHistory(t *testing.T) {
	s := reactionFixture(t, t.TempDir())
	before := time.Now().Add(-time.Second)
	after := before.Add(time.Millisecond)
	m := Message{ChatID: "room", ID: "older", Text: "older message"}
	update := func(at time.Time, list []Reaction) ReactionUpdate {
		return ReactionUpdate{ChatID: m.ChatID, MessageID: m.ID, AsOf: at, Summary: list}
	}
	newer := update(after, []Reaction{{"❤️", 1, true}})
	newer.StageEarly = true
	older := update(before, []Reaction{})
	older.StageEarly = true
	for _, ev := range []Event{
		{Provider: "net", Reactions: []ReactionUpdate{newer}},
		{Provider: "net", Reactions: []ReactionUpdate{older}},
		{Provider: "net", History: true, Message: &m, Reactions: []ReactionUpdate{older}},
	} {
		if err := s.Apply(ev); err != nil {
			t.Fatal(err)
		}
	}
	stored, err := s.message("net", m.ChatID, m.ID)
	if err != nil || !slices.Equal(stored.Reactions, newer.Summary) {
		t.Fatal(stored, err)
	}
}
