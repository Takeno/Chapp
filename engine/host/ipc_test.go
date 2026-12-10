package main

import (
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	"chapp/core"
	"chapp/core/demo"
)

type slowPhotos struct {
	*demo.Provider
	entered chan struct{}
	release chan struct{}
}

func (p slowPhotos) Run(ctx context.Context, emit func(core.Event)) error {
	emit(core.Event{Status: &core.Status{State: "ready"}})
	<-ctx.Done()
	return nil
}

func (p slowPhotos) Avatar(ctx context.Context, peer string) ([]byte, error) {
	close(p.entered)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.release:
		return []byte("image"), nil
	}
}

func TestAvatarDoesNotBlockInbox(t *testing.T) {
	store, err := core.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err = store.Apply(core.Event{Provider: "test", Chat: &core.Chat{ID: "one", Title: "One"}}); err != nil {
		t.Fatal(err)
	}
	photos := slowPhotos{Provider: demo.New(), entered: make(chan struct{}), release: make(chan struct{})}
	e := core.New("demo", store, map[string]core.Provider{"test": photos})
	ctx, cancel := context.WithCancel(t.Context())
	changed, unsubscribe := e.Subscribe()
	defer unsubscribe()
	e.Start(ctx)
	defer e.Wait()
	defer cancel()
	<-changed
	server, client := net.Pipe()
	done := make(chan struct{})
	go func() { defer close(done); serveClient(ctx, cancel, server, e) }()
	defer func() { client.Close(); cancel(); <-done }()
	client.SetDeadline(time.Now().Add(2 * time.Second))
	send, receive := json.NewEncoder(client), json.NewDecoder(client)
	if err := send.Encode(core.Request{ID: "photo", Method: "avatar", Provider: "test", ChatID: "one"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-photos.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("no photo requested")
	}
	if err := send.Encode(core.Request{ID: "list", Method: "snapshot"}); err != nil {
		t.Fatal(err)
	}
	var response reply
	if err := receive.Decode(&response); err != nil || response.ID != "list" {
		t.Fatalf("blocked snapshot: %+v %v", response, err)
	}
	close(photos.release)
	if err := receive.Decode(&response); err != nil || response.ID != "photo" || response.Error != "" {
		t.Fatalf("missing reply: %+v %v", response, err)
	}
}

func TestDemoPublishesIncomingIPCAfterSending(t *testing.T) {
	store, err := core.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := demo.Seed(store, time.Now()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	e := core.New("demo", store, map[string]core.Provider{"telegram": demo.New()})
	changed, unsubscribe := e.Subscribe()
	defer unsubscribe()
	e.Start(ctx)
	defer func() { cancel(); e.Wait() }()
	select {
	case <-changed:
	case <-time.After(2 * time.Second):
		t.Fatal("demo provider did not start")
	}
	server, client := net.Pipe()
	done := make(chan struct{})
	go func() { defer close(done); serveClient(ctx, cancel, server, e) }()
	defer func() { client.Close(); <-done }()
	if err := client.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	send, receive := json.NewEncoder(client), json.NewDecoder(client)
	if err := send.Encode(core.Request{ID: "snapshot", Method: "snapshot"}); err != nil {
		t.Fatal(err)
	}
	type frame struct {
		ID    string `json:"id"`
		Error string `json:"error"`
		Event string `json:"event"`
		core.IncomingMessage
	}
	var startup frame
	if err := receive.Decode(&startup); err != nil || startup.Event != "" || startup.ID != "snapshot" || startup.Error != "" {
		t.Fatalf("snapshot produced notification or failed: %+v %v", startup, err)
	}
	if err := send.Encode(core.Request{ID: "send", Method: "send", Provider: "telegram", ChatID: "studio", Text: "ciao"}); err != nil {
		t.Fatal(err)
	}
	var notification frame
	acknowledged, received := false, false
	for !acknowledged || !received {
		var next frame
		if err := receive.Decode(&next); err != nil {
			t.Fatal(err)
		}
		switch {
		case next.ID == "send":
			if next.Error != "" {
				t.Fatal(next.Error)
			}
			acknowledged = true
		case next.Event == "incoming":
			if received {
				t.Fatalf("duplicate incoming event %+v", next)
			}
			notification, received = next, true
		}
	}
	if notification.Provider != "telegram" || notification.ChatID != "studio" || notification.MessageID == "" ||
		notification.Sender != "Demo" || notification.Text != "Ricevuto! Questa è una risposta automatica della demo." || notification.Title != "Studio Forma" {
		t.Fatalf("unexpected incoming IPC payload %+v", notification)
	}
	if err := send.Encode(core.Request{ID: "read", Method: "read", Provider: "telegram", ChatID: "studio", ThroughID: notification.MessageID}); err != nil {
		t.Fatal(err)
	}
	for {
		var next frame
		if err := receive.Decode(&next); err != nil {
			t.Fatal(err)
		}
		if next.Event == "incoming" {
			t.Fatalf("reading replayed incoming event %+v", next)
		}
		if next.ID == "read" {
			if next.Error != "" {
				t.Fatal(next.Error)
			}
			break
		}
	}
}
