package discord

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"chapp/core"
)

func fixtureDM(t *testing.T, ready string, transport roundTrip) *Provider {
	t.Helper()
	var r roster
	if err := json.Unmarshal([]byte(ready), &r); err != nil {
		t.Fatal(err)
	}
	p := New("fixture")
	ctx, cancel := context.WithCancelCause(t.Context())
	t.Cleanup(func() { cancel(nil) })
	p.live = &session{ctx: ctx, token: "synthetic", dir: r.directory(), emit: func(core.Event) {}, invalidate: cancel}
	p.api.http.Transport = transport
	return p
}

func TestAvatarsOnlyUseFriendCDN(t *testing.T) {
	const ready = `{"user":{"id":"1"},"relationships":[{"id":"2","type":1,"user":{"id":"2","avatar":"a_abcdef0123456789abcdef0123456789"}},{"user_id":"3","type":1},{"id":"4","type":1}],
 "users":[{"id":"3","avatar":"0123456789abcdef0123456789abcdef"}],"private_channels":[
 {"id":"10","type":1,"recipient_ids":["2"]},{"id":"11","type":1,"recipient_ids":["3"]},{"id":"12","type":1,"recipients":[{"id":"4","avatar":"../../bad"}]},{"id":"13","type":1,"recipient_ids":["5"]}]}`
	var urls []string
	p := fixtureDM(t, ready, func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "" || r.Method != "GET" {
			t.Fatal("credentials attached to CDN")
		}
		urls = append(urls, r.URL.String())
		return response(200, "\x89PNG\r\n\x1a\nimage"), nil
	})
	for _, id := range []string{"10", "11"} {
		if image, err := p.Avatar(t.Context(), id); err != nil || len(image) == 0 {
			t.Fatalf("%s: %v", id, err)
		}
	}
	if len(urls) != 2 || urls[0] != "https://cdn.discordapp.com/avatars/2/a_abcdef0123456789abcdef0123456789.png?size=128" || urls[1] != "https://cdn.discordapp.com/avatars/3/0123456789abcdef0123456789abcdef.png?size=128" {
		t.Fatal(urls)
	}
	if _, err := p.Avatar(t.Context(), "13"); !errors.Is(err, errNoFriend) {
		t.Fatal(err)
	}
	if image, _ := p.Avatar(t.Context(), "12"); len(image) > 0 || len(urls) != 2 {
		t.Fatal("invalid avatar path used")
	}
}

func TestRejectAvatarOnRevocation(t *testing.T) {
	var p *Provider
	p = fixtureDM(t, readyFixture, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/embed/avatars/0.png" {
			t.Fatal(r.URL.Path)
		}
		if err := p.dispatch(p.live, "RELATIONSHIP_REMOVE", json.RawMessage(`{"id":"2"}`)); err != nil {
			t.Fatal(err)
		}
		return response(200, "\x89PNG\r\n\x1a\nimage"), nil
	})
	if image, err := p.Avatar(t.Context(), "10"); len(image) != 0 || !errors.Is(err, errNoFriend) {
		t.Fatal("stale image accepted", err)
	}
}
