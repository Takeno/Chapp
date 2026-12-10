package core_test

import (
	"chapp/core"
	"chapp/core/demo"
	"testing"
	"time"
)

func TestNativeIDsAndReadMarkers(t *testing.T) {
	store, err := core.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, p := range []string{"whatsapp", "telegram"} {
		for _, m := range []core.Message{
			{ChatID: "same", ID: "2", Text: "today", Time: 2},
			{ChatID: "same", ID: "1", Text: "yesterday", Time: 1},
			{ChatID: "same", ID: "2", Text: "redelivered", Time: 2},
		} {
			if err := store.Apply(core.Event{Provider: p, Message: &m, History: m.ID == "1"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	changed, err := store.ReadThrough("telegram", "same", "2")
	if err != nil || !changed {
		t.Fatalf("read: %v %v", changed, err)
	}
	chats, err := store.Chats()
	if err != nil || len(chats) != 2 {
		t.Fatalf("chats: %v %v", chats, err)
	}
	for _, c := range chats {
		want := 0
		if c.Provider == "whatsapp" {
			want = 1
		}
		if c.Preview != "today" || c.Unread != want {
			t.Errorf("chat %+v", c)
		}
		msgs, err := store.Messages(c.Provider, c.ID)
		if err != nil || len(msgs) != 2 || msgs[0].ID != "1" {
			t.Errorf("messages: %+v %v", msgs, err)
		}
	}
}

func TestDemoSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	store, err := core.OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = demo.Seed(store, time.Unix(10000, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err = store.ReadThrough("telegram", "studio", "demo-2"); err != nil {
		t.Fatal(err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = core.OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err = demo.Seed(store, time.Now()); err != nil {
		t.Fatal(err)
	}
	chats, err := store.Chats()
	if err != nil || len(chats) != 8 || chats[0].Time >= 10000 {
		t.Fatalf("second seed: %+v %v", chats, err)
	}
	for _, c := range chats {
		if c.ID == "studio" && c.Unread != 0 {
			t.Fatalf("unread reset: %+v", c)
		}
	}
}

func TestLiveProfileBoundToAccount(t *testing.T) {
	store, err := core.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, p := range []string{"telegram", "whatsapp"} {
		for range 2 {
			if err := store.BindAccount(p, "first-"+p); err != nil {
				t.Fatal(err)
			}
		}
		if err := store.BindAccount(p, "different"); err == nil {
			t.Fatal("different account reused an inbox")
		}
	}
}
