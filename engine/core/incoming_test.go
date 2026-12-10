package core

import (
	"strconv"
	"testing"
)

func TestIncomingNotifiesOnlyOnFirstLiveInsert(t *testing.T) {
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	engine := New("demo", store, nil)
	engine.receive(Event{Provider: "telegram", Chat: &Chat{ID: "room", Title: "Studio"}})
	incoming, _, unsubscribe := engine.SubscribeIncoming()
	defer unsubscribe()

	emit := func(message Message, history, edit bool) {
		engine.receive(Event{Provider: "telegram", Message: &message, History: history, EditOnly: edit})
	}
	emit(Message{ID: "from-history", ChatID: "room", Text: "old"}, true, false)
	emit(Message{ID: "from-history", ChatID: "room", Text: "old", SenderID: "now-known"}, false, false)
	emit(Message{ID: "unknown", ChatID: "room", Text: "edit missing message"}, false, true)
	emit(Message{ID: "sent", ChatID: "room", Text: "outgoing", Outgoing: true}, false, false)
	emit(Message{ID: "new", ChatID: "room", Sender: "Nina", Text: "ciao"}, false, false)
	emit(Message{ID: "new", ChatID: "room", Sender: "Nina", SenderID: "2", Text: "ciao"}, false, false)
	emit(Message{ID: "new", ChatID: "room", Sender: "Nina", SenderID: "2", Text: "testo corretto"}, false, true)
	if _, err := store.ReadThrough("telegram", "room", "new"); err != nil {
		t.Fatal(err)
	}

	want := IncomingMessage{Provider: "telegram", ChatID: "room", MessageID: "new", Sender: "Nina", Text: "ciao", Title: "Studio"}
	select {
	case got := <-incoming:
		if got != want {
			t.Fatalf("incoming event = %+v, want %+v", got, want)
		}
	default:
		t.Fatal("first live incoming message did not generate an event")
	}
	select {
	case got := <-incoming:
		t.Fatalf("unexpected second incoming event %+v", got)
	default:
	}
}

func TestIncomingQueueKeepsEachArrivalAndIsolatesSlowSubscribers(t *testing.T) {
	engine := New("demo", nil, nil)
	slow, overflow, stopSlow := engine.SubscribeIncoming()
	defer stopSlow()
	active, activeOverflow, stopActive := engine.SubscribeIncoming()
	defer stopActive()
	for i := 0; i <= cap(slow); i++ {
		message := IncomingMessage{MessageID: strconv.Itoa(i)}
		engine.mu.Lock()
		engine.publishIncomingLocked(message)
		engine.mu.Unlock()
		select {
		case got := <-active:
			if got != message {
				t.Fatalf("active client received %+v, want %+v", got, message)
			}
		default:
			t.Fatalf("active client missed message %d", i)
		}
	}
	select {
	case <-overflow:
	default:
		t.Fatal("saturated client was left subscribed")
	}
	select {
	case <-activeOverflow:
		t.Fatal("healthy client was disconnected")
	default:
	}
	for i := range cap(slow) {
		select {
		case got := <-slow:
			if got.MessageID != strconv.Itoa(i) {
				t.Fatalf("queued burst is out of order at %d: %+v", i, got)
			}
		default:
			t.Fatalf("queued burst lost event %d", i)
		}
	}
}
