package core

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

type photoSource struct {
	Provider
	fetch func(context.Context, string) ([]byte, error)
}

func (p photoSource) Avatar(ctx context.Context, id string) ([]byte, error) { return p.fetch(ctx, id) }

func TestAvatarRequest(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { store.Close() }()
	calls := 0
	source := photoSource{fetch: func(ctx context.Context, id string) ([]byte, error) {
		calls++
		switch id {
		case "sender":
			return []byte("abc"), nil
		case "group":
			return nil, nil
		default:
			return nil, errors.New("unexpected fetch")
		}
	}}
	engine := New("live", store, map[string]Provider{"one": source, "two": source})
	for _, network := range []string{"one", "two"} {
		if err := store.Apply(Event{Provider: network, Message: &Message{ChatID: "group", ID: "42", SenderID: "sender"}}); err != nil {
			t.Fatal(err)
		}
		engine.receive(Event{Provider: network, Status: &Status{State: "ready"}})
	}
	messages, err := store.Messages("one", "group")
	if err != nil || len(messages) != 1 {
		t.Fatal(err)
	}
	data, _ := json.Marshal(messages[0])
	var route struct{ AvatarID string }
	if json.Unmarshal(data, &route) != nil || route.AvatarID != "sender" {
		t.Errorf("missing sender route: %s", data)
	}
	request := func(network, id, want string) {
		t.Helper()
		result, err := engine.Handle(t.Context(), Request{Method: "avatar", Provider: network, ChatID: id})
		data, _ := json.Marshal(result)
		if err != nil || string(data) != want {
			t.Fatalf("%s/%s: %s %v", network, id, data, err)
		}
	}
	if _, err := engine.Handle(t.Context(), Request{Method: "avatar", Provider: "one", ChatID: "unknown"}); err == nil {
		t.Error("unknown peer accepted")
	}
	for range 2 {
		request("one", "sender", `{"image":"YWJj"}`)
		request("one", "group", "{}")
	}
	request("two", "sender", `{"image":"YWJj"}`)
	if calls != 3 {
		t.Fatalf("unexpected fetch count %d", calls)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	engine = New("live", store, map[string]Provider{"one": source})
	request("one", "sender", `{"image":"YWJj"}`)
	if calls != 3 {
		t.Fatal("cold network fetch on restart")
	}
}

func TestConcurrentAvatarAndRetry(t *testing.T) {
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Apply(Event{Provider: "net", Chat: &Chat{ID: "id", Title: "test"}}); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	source := photoSource{fetch: func(ctx context.Context, id string) ([]byte, error) {
		if calls.Add(1) == 1 {
			return nil, errors.New("temporary")
		}
		time.Sleep(10 * time.Millisecond)
		return []byte("data"), nil
	}}
	engine := New("live", store, map[string]Provider{"net": source})
	engine.receive(Event{Provider: "net", Status: &Status{State: "ready"}})
	req := Request{Method: "avatar", Provider: "net", ChatID: "id"}
	_, _ = engine.Handle(t.Context(), req)
	results := make(chan bool, 10)
	for range cap(results) {
		go func() {
			result, err := engine.Handle(t.Context(), req)
			data, _ := json.Marshal(result)
			results <- err == nil && string(data) == `{"image":"ZGF0YQ=="}`
		}()
	}
	for range cap(results) {
		if !<-results {
			t.Error("missing photo")
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("got %d calls", calls.Load())
	}
}
