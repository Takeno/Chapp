package discord

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"chapp/core"
)

const readyFixture = `{"user":{"id":"1"},"relationships":[{"id":"2","type":1}],"private_channels":[{"id":"10","type":1,"recipients":[{"username":"Ada","id":"2"}]},{"id":"11","type":1,"recipient_ids":["3"]},{"id":"12","type":3,"recipient_ids":["2"]}]}`
const incomingFixture = `{"id":"103","channel_id":"10","author":{"id":"2"},"content":"live"}`

type memoryStore struct{ token string }

func (s *memoryStore) Load() (string, error) { return s.token, nil }

func (s *memoryStore) Save(t string) error { s.token = t; return nil }

func (s *memoryStore) Delete() error { s.token = ""; return nil }

func TestProviderFriendLifecycle(t *testing.T) {
	p := New("test")
	vault := &memoryStore{}
	p.vault = vault
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	p.login = func(ctx context.Context, show func(string)) (string, error) {
		show("https://discord.com/ra/test")
		return "local-secret", nil
	}
	type push struct{ name, data string }
	events := make(chan push)
	p.gateway = func(ctx context.Context, token string, dispatch func(string, json.RawMessage) error) error {
		if token != "local-secret" {
			return errUnauthorized
		}
		if err := dispatch("READY", json.RawMessage(readyFixture)); err != nil {
			return err
		}
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case e := <-events:
				if err := dispatch(e.name, json.RawMessage(e.data)); err != nil {
					return err
				}
			}
		}
	}
	var writes atomic.Int32
	var revoked atomic.Bool
	p.api.http.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v10/users/@me/relationships":
			if revoked.Load() {
				return response(200, "[]"), nil
			}
			return response(200, `[{"id":"2","type":1}]`), nil
		case "GET /api/v10/channels/10/messages":
			return response(200, `[{"id":"101","channel_id":"10","author":{"id":"2"},"content":"history"},{"id":"100","channel_id":"11","author":{"id":"3"},"content":"denied"}]`), nil
		case "POST /api/v10/channels/10/messages":
			writes.Add(1)
			raw, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(raw), `"message_id":"101"`) {
				t.Error("missing reply")
			}
			return response(200, `{"id":"102","author":{"id":"1"},"content":"ok","channel_id":"10"}`), nil
		case "PATCH /api/v10/channels/10/messages/102":
			writes.Add(1)
			return response(200, `{"id":"102","author":{"id":"1"},"content":"edit","channel_id":"10"}`), nil
		}
		t.Errorf("unapproved request %v", r.URL)
		return response(403, ""), nil
	})
	store, err := core.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	e := core.New("live", store, map[string]core.Provider{"discord": p})
	changes, unsub := e.Subscribe()
	defer unsub()
	alerts, _, unsubAlerts := e.SubscribeIncoming()
	defer unsubAlerts()
	e.Start(ctx)
	defer func() { cancel(); e.Wait() }()
	wait := func(state, challenge, preview string, count int) {
		t.Helper()
		for {
			res, err := e.Handle(ctx, core.Request{Method: "snapshot"})
			if err != nil {
				t.Fatal(err)
			}
			s := res.(core.Snapshot)
			if a := s.Accounts[0]; a.State == state && a.Challenge == challenge && len(s.Chats) == count && (count == 0 || (s.Chats[0].ID == "10" && s.Chats[0].Preview == preview)) {
				return
			}
			select {
			case <-changes:
			case <-ctx.Done():
				t.Fatalf("last snapshot: %+v", s)
			}
		}
	}
	wait("auth", "connect", "", 0)
	if err := p.Auth(ctx, "connect"); err != nil {
		t.Fatal(err)
	}
	wait("ready", "", "history", 1)
	if vault.token != "local-secret" {
		t.Fatal("session not saved")
	}
	emit := func(name, data string) {
		t.Helper()
		select {
		case events <- push{name, data}:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	emit("MESSAGE_CREATE", strings.Replace(incomingFixture, `"10"`, `"11"`, 1))
	emit("MESSAGE_CREATE", incomingFixture)
	wait("ready", "", "live", 1)
	select {
	case a := <-alerts:
		if a.Text != "live" {
			t.Fatal(a)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	send := core.Request{Method: "send", Provider: "discord", ChatID: "10", Text: "ok", ReplyToID: "101"}
	if _, err := e.Handle(ctx, send); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Handle(ctx, core.Request{Method: "edit", Provider: "discord", ChatID: "10", Text: "edit", MessageID: "102"}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Send(ctx, "11", "bad", nil); !errors.Is(err, errNoFriend) {
		t.Fatal(err)
	}
	emit("RELATIONSHIP_REMOVE", `{"id":"2","type":1}`)
	wait("ready", "", "", 0)
	if _, err := e.Handle(ctx, send); err == nil {
		t.Fatal("revoked chat accepted")
	}
	emit("MESSAGE_CREATE", `{"id":"104","channel_id":"10","author":{"id":"2"},"content":"denied"}`)
	emit("RELATIONSHIP_ADD", `{"id":"2","type":1}`)
	wait("ready", "", "live", 1)
	revoked.Store(true)
	if _, err := e.Handle(ctx, send); !errors.Is(err, errNoFriend) {
		t.Fatal(err)
	}
	wait("ready", "", "", 0)
	if writes.Load() != 2 {
		t.Fatalf("unexpected number of writes %d", writes.Load())
	}
	if err := p.Auth(ctx, "disconnect"); err != nil {
		t.Fatal(err)
	}
	wait("auth", "connect", "", 0)
	if vault.token != "" {
		t.Fatal("left session in keychain")
	}
}

func TestLazyHistoryAndRevocationDuringFetch(t *testing.T) {
	p := New("test")
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	var r roster
	if err := json.Unmarshal([]byte(readyFixture), &r); err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	p.api.http.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/api/v10/channels/10/messages" {
			t.Error(req.URL)
		}
		close(started)
		select {
		case <-release:
		case <-ctx.Done():
		}
		return response(200, "["+incomingFixture+"]"), nil
	})
	s := &session{ctx: ctx, dir: r.directory(), emit: func(e core.Event) {
		if e.Message != nil {
			t.Error("revoked history reached inbox")
		}
	}}
	p.live = s
	p.startHistory(s, nil)
	defer func() { cancel(); s.history.Wait() }()
	p.RequestHistory("11")
	p.RequestHistory("10")
	p.RequestHistory("10")
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("missing on-demand request")
	}
	if err := p.dispatch(s, "RELATIONSHIP_REMOVE", json.RawMessage(`{"id":"2"}`)); err != nil {
		t.Fatal(err)
	}
	close(release)
}

func TestRejectInvalidRosterAndExpiredSession(t *testing.T) {
	for _, tc := range []struct {
		name     string
		response error
		state    string
	}{{"invalid", nil, "error"}, {"expired", errUnauthorized, "auth"}} {
		t.Run(tc.name, func(t *testing.T) {
			p := New("test")
			vault := &memoryStore{token: "stored"}
			p.vault = vault
			p.gateway = func(ctx context.Context, token string, dispatch func(string, json.RawMessage) error) error {
				if token != "stored" {
					t.Error("did not use saved session")
				}
				if tc.response != nil {
					return tc.response
				}
				return dispatch("READY", json.RawMessage(`{"user":{"id":"1"},"private_channels":[]}`))
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			got := false
			p.Run(ctx, func(e core.Event) {
				if e.AccountID != "" || e.Chat != nil || e.Message != nil {
					t.Error("published invalid session")
				}
				if e.Status != nil && e.Status.State == tc.state {
					got = true
					cancel()
				}
			})
			if !got || p.AllowsChat("10") || (tc.response == errUnauthorized && vault.token != "") {
				t.Fatal("unexpected session state")
			}
		})
	}
}

func TestSessionRotationAndVerification(t *testing.T) {
	p := New("test")
	vault := &memoryStore{token: "old"}
	p.vault = vault
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	p.gateway = func(ctx context.Context, token string, dispatch func(string, json.RawMessage) error) error {
		if err := dispatch("READY", json.RawMessage(`{"user":{"id":"1"},"auth_token":"new","relationships":[],"private_channels":[]}`)); err != nil {
			return err
		}
		if p.live.token != "new" || vault.token != "new" {
			t.Error("token was not rotated")
		}
		return dispatch("USER_REQUIRED_ACTION_UPDATE", json.RawMessage(`{"required_action":"VERIFY_EMAIL"}`))
	}
	if err := p.runAccount(ctx, "old", func(core.Event) {}); !errors.Is(err, errRestricted) {
		t.Fatalf("security check did not interrupt connection: %v", err)
	}
}

func TestRemovalWhileConfirmingFriendship(t *testing.T) {
	p := New("test")
	var r roster
	if err := json.Unmarshal([]byte(readyFixture), &r); err != nil {
		t.Fatal(err)
	}
	s := &session{ctx: t.Context(), dir: r.directory(), emit: func(core.Event) {}}
	p.live = s
	p.api.http.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.Method != "GET" {
			t.Fatal("message sent after revocation")
		}
		if err := p.dispatch(s, "RELATIONSHIP_REMOVE", json.RawMessage(`{"id":"2"}`)); err != nil {
			t.Fatal(err)
		}
		return response(200, `[{"id":"2","type":1}]`), nil
	})
	if _, err := p.Send(t.Context(), "10", "private", nil); !errors.Is(err, errNoFriend) {
		t.Fatal(err)
	}
}
