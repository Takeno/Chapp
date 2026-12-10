package discord

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"chapp/core"
)

const reactionTestProxy = "https://media.discordapp.net/external/Wu8k1nHgBgkD2pQ9Vf1M2C0JXzsPwS6fTeOmipJ1nWk/https/media.tenor.com/a/cat"

func reactionProvider(t *testing.T, transport roundTrip) (*Provider, *session, chan core.Event) {
	t.Helper()
	var ready roster
	if err := json.Unmarshal([]byte(readyFixture), &ready); err != nil {
		t.Fatal(err)
	}
	events := make(chan core.Event, 8)
	ctx, cancel := context.WithCancelCause(t.Context())
	p := New("test")
	s := &session{ctx: ctx, token: "local-test", dir: ready.directory(), invalidate: cancel,
		emit: func(ev core.Event) { events <- ev }}
	p.live = s
	p.api.http.Transport = transport
	t.Cleanup(func() {
		cancel(nil)
		s.history.Wait()
	})
	return p, s, events
}

func TestDiscordToggleReactionUsesPersonalAccountRoutes(t *testing.T) {
	var calls []string
	added := false
	p, _, _ := reactionProvider(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "discord.com" || r.Header.Get("Authorization") != "local-test" {
			t.Errorf("wrong reaction request host or authentication: %v", r.URL)
		}
		path := r.URL.EscapedPath()
		calls = append(calls, r.Method+" "+path)
		switch {
		case path == "/api/v10/users/@me/relationships":
			return response(http.StatusOK, `[{"id":"2","type":1}]`), nil
		case r.Method == http.MethodPut && path == "/api/v10/channels/10/messages/103/reactions/%E2%9D%A4%EF%B8%8F/@me" && r.URL.Query().Get("type") == "0":
			added = true
			return response(http.StatusNoContent, ""), nil
		case r.Method == http.MethodDelete && path == "/api/v10/channels/10/messages/103/reactions/%E2%9D%A4%EF%B8%8F/0/@me":
			added = false
			return response(http.StatusNoContent, ""), nil
		case r.Method == http.MethodGet && path == "/api/v10/channels/10/messages" &&
			r.URL.Query().Get("limit") == "1" && r.URL.Query().Get("around") == "103":
			if added {
				return response(http.StatusOK, `[{"id":"103","channel_id":"10","author":{"id":"2"},"reactions":[
					{"emoji":{"id":null,"name":"❤"},"count":3,"count_details":{"normal":2,"burst":1},"me":true},
					{"emoji":{"id":null,"name":"👍"},"count":1,"me":true},
					{"emoji":{"id":"333","name":"🐈"},"count":2,"me":true},
					{"emoji":{"id":null,"name":"🔥"},"count":1,"count_details":{"normal":0,"burst":1},"me_burst":true}
				]}]`), nil
			}
			return response(http.StatusOK, `[{"id":"103","channel_id":"10","author":{"id":"2"},"reactions":[
				{"emoji":{"id":null,"name":"❤"},"count":1,"me":false},
				{"emoji":{"id":null,"name":"👍"},"count":1,"me":true}
			]}]`), nil
		}
		t.Errorf("unexpected reaction request: %s %s", r.Method, r.URL)
		return response(http.StatusForbidden, ""), nil
	})
	m := core.Message{ID: "103", ChatID: "10"}
	for _, remove := range []bool{false, true} {
		ack, err := p.ToggleReaction(t.Context(), m, "❤", remove)
		if err != nil {
			t.Fatal(err)
		}
		count := 2
		if remove {
			count = 1
		}
		if ack.ChatID != "10" || ack.MessageID != "103" || ack.AsOf.IsZero() || !slices.Equal(ack.Summary, []core.Reaction{
			{Emoji: "❤️", Count: count, Mine: !remove}, {Emoji: "👍", Count: 1, Mine: true},
		}) {
			t.Fatalf("unexpected confirmation: %+v", ack)
		}
	}
	if len(calls) != 6 {
		t.Fatalf("unexpected request sequence %v", calls)
	}
	if _, err := p.ToggleReaction(t.Context(), core.Message{ID: "103", ChatID: "11"}, "👍", false); !errors.Is(err, errNoFriend) {
		t.Fatal("sent outside of friend DM", err)
	}
	if _, err := p.ToggleReaction(t.Context(), m, "foo:123", false); err == nil || len(calls) != 6 {
		t.Fatal("accepted custom reaction", err, calls)
	}
}

func TestDiscordReactionReplacementReadsNativeSelection(t *testing.T) {
	var deletes []string
	puts := 0
	p, _, _ := reactionProvider(t, func(r *http.Request) (*http.Response, error) {
		switch r.Method {
		case http.MethodGet:
			if r.URL.Path == "/api/v10/users/@me/relationships" {
				return response(http.StatusOK, `[{"id":"2","type":1}]`), nil
			}
			if len(deletes) == 1 {
				return response(http.StatusOK, `[{"id":"103","channel_id":"10","author":{"id":"2"},"reactions":[
					{"emoji":{"id":null,"name":"😂"},"count":2,"me":true}
				]}]`), nil
			}
			return response(http.StatusOK, `[{"id":"103","channel_id":"10","author":{"id":"2"},"reactions":[
				{"emoji":{"id":null,"name":"❤"},"count":1,"me":true},
				{"emoji":{"id":null,"name":"😂"},"count":2,"me":true},
				{"emoji":{"id":"999","name":"cat"},"count":1,"me":true},
				{"emoji":{"id":null,"name":"👍"},"count":1,"me_burst":true,"count_details":{"normal":0,"burst":1}}
			]}]`), nil
		case http.MethodDelete:
			deletes = append(deletes, r.URL.Path)
		case http.MethodPut:
			puts++
		}
		return response(http.StatusNoContent, ""), nil
	})
	ack, err := p.SetReaction(t.Context(), core.Message{ID: "103", ChatID: "10"}, "😂")
	if err != nil {
		t.Fatal(err)
	}
	if puts != 0 || !slices.Equal(deletes, []string{"/api/v10/channels/10/messages/103/reactions/❤/0/@me"}) ||
		!slices.Equal(ack.Summary, []core.Reaction{{Emoji: "😂", Count: 2, Mine: true}}) {
		t.Fatal(puts, deletes, ack)
	}
}

func TestDiscordHistoryPublishesEmptyAndNonEmptyReactionSnapshots(t *testing.T) {
	p, s, events := reactionProvider(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/api/v10/channels/10/messages" || r.URL.Query().Get("limit") != "30" {
			t.Errorf("unexpected history request: %s", r.URL)
		}
		return response(http.StatusOK, `[
			{"id":"104","channel_id":"10","author":{"id":"2"},"reactions":[{"emoji":{"id":null,"name":"😂"},"count":2,"me":true}]},
			{"id":"103","channel_id":"10","author":{"id":"2"}},
			{"id":"102","channel_id":"11","author":{"id":"3"}}
		]`), nil
	})
	if err := p.loadHistory(s, "10"); err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 {
		t.Fatalf("published %d events", len(events))
	}
	for _, want := range []struct {
		id      string
		summary []core.Reaction
	}{{"103", []core.Reaction{}}, {"104", []core.Reaction{{Emoji: "😂", Count: 2, Mine: true}}}} {
		event := <-events
		if !event.History || event.Message.ID != want.id || len(event.Reactions) != 1 {
			t.Fatalf("unexpected history event %+v", event)
		}
		got := event.Reactions[0]
		if got.AsOf.IsZero() || got.Summary == nil || !slices.Equal(got.Summary, want.summary) {
			t.Fatalf("unexpected history reaction snapshot %+v", got)
		}
	}
}

func TestDiscordGatewayRefreshRejectsUnrelatedReactionEvents(t *testing.T) {
	p, s, events := reactionProvider(t, func(r *http.Request) (*http.Response, error) {
		t.Errorf("unexpected request: %s", r.URL)
		return response(http.StatusForbidden, ""), nil
	})
	s.reactionRefresh = reactionRefreshQueue{requests: make(chan messageTarget, 8), pending: make(map[messageTarget]bool)}
	for _, raw := range []string{
		`{"channel_id":"11","message_id":"103","user_id":"3","emoji":{"id":null,"name":"👍"}}`,
		`{"channel_id":"12","message_id":"103","user_id":"2","emoji":{"id":null,"name":"👍"}}`,
		`{"channel_id":"10","message_id":"103","guild_id":"8","user_id":"2","emoji":{"id":null,"name":"👍"}}`,
		`{"channel_id":"10","message_id":"103","user_id":"3","emoji":{"id":null,"name":"👍"}}`,
		`{"channel_id":"10","message_id":"103","user_id":"2","message_author_id":"3","emoji":{"id":null,"name":"👍"}}`,
		`{"channel_id":"10","message_id":"103","user_id":"2","emoji":{"id":"99","name":"👍"}}`,
		`{"channel_id":"10","message_id":"103","user_id":"2","emoji":{"id":null,"name":"👍"},"type":1}`,
	} {
		if err := p.dispatch(s, "MESSAGE_REACTION_ADD", json.RawMessage(raw)); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.reactionRefresh.requests) != 0 || len(events) != 0 {
		t.Fatal("queued reactions outside the supported friend DM scope")
	}
	for _, name := range []string{"MESSAGE_REACTION_ADD", "MESSAGE_REACTION_REMOVE", "MESSAGE_REACTION_REMOVE_EMOJI", "MESSAGE_REACTION_REMOVE_ALL"} {
		raw := json.RawMessage(`{"channel_id":"10","message_id":"103","user_id":"2","emoji":{"id":null,"name":"👍"}}`)
		if err := p.dispatch(s, name, raw); err != nil {
			t.Fatal(err)
		}
	}
	raw := json.RawMessage(`{"id":"103","channel_id":"10","embeds":[{"type":"gifv"}]}`)
	if err := p.dispatch(s, "MESSAGE_UPDATE", raw); err != nil {
		t.Fatal(err)
	}
	raw = json.RawMessage(`{"id":"104","channel_id":"10","embeds":[{"type":"image","thumbnail":{"proxy_url":"` + reactionTestProxy + `.png"}}]}`)
	if err := p.dispatch(s, "MESSAGE_UPDATE", raw); err != nil {
		t.Fatal(err)
	}
	target := messageTarget{chat: "10", id: "103"}
	if len(s.reactionRefresh.requests) != 1 || !s.reactionRefresh.pending[target] || len(events) != 0 {
		t.Fatal("did not coalesce the reaction and deferred GIF updates")
	}
}

func TestDiscordLiveSnapshotAndLateGIF(t *testing.T) {
	var mode atomic.Int32
	p, s, events := reactionProvider(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/api/v10/channels/10/messages" || r.URL.Query().Get("around") != "103" {
			t.Errorf("unexpected refresh request: %s", r.URL)
			return response(http.StatusForbidden, ""), nil
		}
		switch mode.Load() {
		case 0:
			return response(http.StatusOK, `[{"id":"103","channel_id":"10","author":{"id":"2"},
				"reactions":[{"emoji":{"id":null,"name":"👍"},"count":1}]}]`), nil
		case 1:
			return response(http.StatusOK, `[{"id":"103","channel_id":"10","author":{"id":"2"}}]`), nil
		case 2:
			return response(http.StatusOK, `[{"id":"103","channel_id":"10","author":{"id":"2"},
				"embeds":[{"type":"gifv","video":{"proxy_url":"`+reactionTestProxy+`.mp4"}}]}]`), nil
		default:
			return response(http.StatusOK, `[{"id":"103","channel_id":"10","author":{"id":"2"},
				"embeds":[{"type":"image","thumbnail":{"proxy_url":"`+reactionTestProxy+`.gif"}}]}]`), nil
		}
	})
	p.startMessageRefresh(s)
	dispatch := func(name, raw string) core.Event {
		t.Helper()
		if err := p.dispatch(s, name, json.RawMessage(raw)); err != nil {
			t.Fatal(err)
		}
		select {
		case event := <-events:
			return event
		case <-time.After(5 * time.Second):
			t.Fatal("no refresh result")
			return core.Event{}
		}
	}
	const event = `{"channel_id":"10","message_id":"103","user_id":"2","emoji":{"id":null,"name":"👍"}}`
	added := dispatch("MESSAGE_REACTION_ADD", event)
	if added.Message != nil || len(added.Reactions) != 1 || added.Reactions[0].AsOf.IsZero() || !added.Reactions[0].StageEarly ||
		!slices.Equal(added.Reactions[0].Summary, []core.Reaction{{Emoji: "👍", Count: 1}}) {
		t.Fatalf("unexpected add event %+v", added)
	}
	mode.Store(1)
	removed := dispatch("MESSAGE_REACTION_REMOVE", event)
	if removed.Message != nil || len(removed.Reactions) != 1 || removed.Reactions[0].Summary == nil || len(removed.Reactions[0].Summary) != 0 {
		t.Fatalf("unexpected remove event %+v", removed)
	}
	mode.Store(2)
	gif := dispatch("MESSAGE_UPDATE", `{"id":"103","channel_id":"10","embeds":[{"type":"gifv"}]}`)
	if !gif.History || gif.EditOnly || gif.Message == nil || gif.Message.Edited ||
		gif.Message.Media == nil || gif.Message.Media.Kind != "video" || len(gif.Reactions) != 1 {
		t.Fatalf("unexpected GIF event %+v, message %+v", gif, gif.Message)
	}
	mode.Store(3)
	gif = dispatch("MESSAGE_UPDATE", `{"id":"103","channel_id":"10","embeds":[{"type":"image","thumbnail":{"proxy_url":"`+reactionTestProxy+`.gif"}}]}`)
	if !gif.History || gif.EditOnly || gif.Message == nil || gif.Message.Edited ||
		gif.Message.Media == nil || gif.Message.Media.MIME != "image/gif" || len(gif.Reactions) != 1 {
		t.Fatalf("unexpected GIF image event %+v, message %+v", gif, gif.Message)
	}
}

func TestDiscordReactionRefreshDiscardsResponseAfterFriendRevocation(t *testing.T) {
	requested := make(chan struct{})
	release := make(chan struct{})
	p, s, events := reactionProvider(t, func(r *http.Request) (*http.Response, error) {
		close(requested)
		select {
		case <-release:
		case <-r.Context().Done():
		}
		return response(http.StatusOK, `[{"id":"103","channel_id":"10","author":{"id":"2"},
			"reactions":[{"emoji":{"id":null,"name":"👍"},"count":1}]}]`), nil
	})
	done := make(chan error, 1)
	go func() { done <- p.refreshMessage(s, messageTarget{chat: "10", id: "103"}, false) }()
	select {
	case <-requested:
	case <-time.After(5 * time.Second):
		t.Fatal("no refresh request")
	}
	if err := p.dispatch(s, "RELATIONSHIP_REMOVE", json.RawMessage(`{"id":"2"}`)); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; !errors.Is(err, errNoFriend) {
		t.Fatal(err)
	}
	if len(events) != 1 || len((<-events).Reactions) != 0 {
		t.Fatal("published reactions after friendship was revoked")
	}
}
