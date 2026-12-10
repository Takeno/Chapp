package core

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

type receiptFunc func(context.Context, string, []Message) error

func (f receiptFunc) MarkRead(ctx context.Context, chat string, messages []Message) error {
	return f(ctx, chat, messages)
}

func TestReadBoundaryAndRecovery(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	put := func(id string) {
		t.Helper()
		m := &Message{ID: id, ChatID: "group", Time: 42, NativeChatID: "native-group", SenderID: "sender-" + id}
		if err := store.Apply(Event{Provider: "wa", Message: m}); err != nil {
			t.Fatal(err)
		}
	}
	put("first")
	put("second")
	if changed, err := store.ReadThrough("wa", "group", "first"); err != nil || !changed {
		t.Fatalf("read: %v %v", changed, err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	chats, err := store.Chats()
	if err != nil || len(chats) != 1 || !chats[0].ReadPending || chats[0].Unread != 1 {
		t.Fatalf("after restart: %+v %v", chats, err)
	}
	engine := New("live", store, nil)
	engine.receive(Event{Provider: "wa", Status: &Status{State: "ready"}})
	attempts := 0
	send := receiptFunc(func(ctx context.Context, chat string, batch []Message) error {
		attempts++
		id := "first"
		if attempts == 3 {
			id = "second"
		}
		if chat != "group" || len(batch) != 1 || batch[0].ID != id || batch[0].SenderID != "sender-"+id || batch[0].NativeChatID != "native-group" {
			t.Fatalf("unexpected receipt batch: %+v", batch)
		}
		if attempts == 1 {
			return errors.New("temporary failure")
		}
		if attempts == 2 {
			put("third")
			if _, err := store.ReadThrough("wa", "group", "second"); err != nil {
				t.Fatal(err)
			}
		}
		return nil
	})
	if engine.flushChat(t.Context(), "wa", "group", send) == nil {
		t.Fatal("first receipt should fail")
	}
	if err := engine.flushChat(t.Context(), "wa", "group", send); err != nil || attempts != 3 {
		t.Fatalf("recovery: attempts=%d err=%v", attempts, err)
	}
	chats, err = store.Chats()
	if err != nil || len(chats) != 1 || chats[0].ReadPending || chats[0].Unread != 1 {
		t.Fatalf("read after concurrent arrival: %+v %v", chats, err)
	}
}

func TestTypingIsolationAndExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		engine := New("demo", nil, nil)
		typing := func(who string, active bool) {
			engine.receive(Event{Provider: "wa", Typing: &Typing{ChatID: "group", SenderID: who, Sender: who, Active: active}})
		}
		check := func(names ...string) {
			t.Helper()
			synctest.Wait()
			rows := []ChatRow{{Provider: "wa", Chat: Chat{ID: "group"}}, {Provider: "tg", Chat: Chat{ID: "group"}}}
			engine.mu.Lock()
			engine.decorateLocked(rows)
			engine.mu.Unlock()
			if !slices.Equal(rows[0].Typing, names) || len(rows[1].Typing) != 0 {
				t.Fatalf("unexpected typing state %+v", rows)
			}
		}
		typing("Anna", true)
		typing("Marco", true)
		check("Anna", "Marco")
		time.Sleep(4 * time.Second)
		typing("Anna", true)
		typing("Marco", false)
		time.Sleep(4 * time.Second)
		check("Anna")
		time.Sleep(typingLifetime)
		check()
		typing("Anna", true)
		engine.receive(Event{Provider: "wa", Status: &Status{State: "offline"}})
		check()
	})
}

func TestLocallyReadHistorySyncsOnlyAtVisibleBoundary(t *testing.T) {
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, id := range []string{"older", "latest"} {
		if err := store.Apply(Event{Provider: "wa", History: true, Message: &Message{ChatID: "dm", ID: id, Time: 10}}); err != nil {
			t.Fatal(err)
		}
	}
	chats, err := store.Chats()
	if err != nil || len(chats) != 1 || !chats[0].NeedsReadSync || chats[0].Unread != 0 || chats[0].ReadPending {
		t.Fatalf("before opening: %+v %v", chats, err)
	}
	if changed, err := store.ReadThrough("wa", "dm", "latest"); err != nil || !changed {
		t.Fatalf("first read: %v %v", changed, err)
	}
	batch, err := store.receiptBatch("wa", "dm")
	if err != nil || len(batch) != 1 || batch[0].ID != "latest" {
		t.Fatalf("batch: %+v %v", batch, err)
	}
	if err := store.acknowledge("wa", batch); err != nil {
		t.Fatal(err)
	}
	if changed, err := store.ReadThrough("wa", "dm", "latest"); err != nil || changed {
		t.Fatalf("duplicate read: %v %v", changed, err)
	}
}

func TestHistoricalReadBehindOutgoingMessage(t *testing.T) {
	s, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, m := range []Message{
		{ID: "91", ChatID: "dm", Time: 10},
		{ID: "92", ChatID: "dm", Time: 11, Outgoing: true},
	} {
		if err := s.Apply(Event{Provider: "telegram", Message: &m, History: true}); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := s.Chats()
	if err != nil || len(rows) != 1 || !rows[0].NeedsReadSync {
		t.Fatalf("history needs receipt: %+v %v", rows, err)
	}
	if changed, err := s.ReadThrough("telegram", "dm", "92"); !changed || err != nil {
		t.Fatal("last shown was outgoing", err)
	}
	batch, err := s.receiptBatch("telegram", "dm")
	if err != nil || len(batch) != 1 || batch[0].ID != "91" {
		t.Fatalf("wrong receipt: %+v %v", batch, err)
	}
	if err = s.acknowledge("telegram", batch); err != nil {
		t.Fatal(err)
	}
	rows, err = s.Chats()
	if err != nil || len(rows) != 1 || rows[0].NeedsReadSync {
		t.Fatalf("repeated read: %+v %v", rows, err)
	}
}

func TestNativeSequenceOrdersSameSecondHistory(t *testing.T) {
	s, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, m := range []Message{
		{ID: "100", ChatID: "dm", Time: 10, Sequence: 100, Text: "latest"},
		{ID: "99", ChatID: "dm", Time: 10, Sequence: 99, Text: "earlier"},
	} {
		if err := s.Apply(Event{Provider: "telegram", Message: &m}); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := s.Chats()
	if err != nil || len(rows) != 1 || rows[0].Preview != "latest" {
		t.Fatalf("wrong preview: %+v %v", rows, err)
	}
	messages, err := s.Messages("telegram", "dm")
	if err != nil || len(messages) != 2 || messages[1].ID != "100" {
		t.Fatalf("timeline: %+v %v", messages, err)
	}
	if changed, err := s.ReadThrough("telegram", "dm", "99"); !changed || err != nil {
		t.Fatal(err)
	}
	batch, err := s.receiptBatch("telegram", "dm")
	if err != nil || len(batch) != 1 || batch[0].ID != "99" {
		t.Fatalf("read past boundary: %+v %v", batch, err)
	}
}

const revertOutgoingReads = revertUnsupportedMessages + `
        DROP TRIGGER match_early_read;
        DROP TABLE early_reads;
        DROP TRIGGER peer_read;
        DROP INDEX seen_timeline;
        DROP INDEX sent_timeline;
        ALTER TABLE messages DROP COLUMN peer_read_at;
        PRAGMA user_version=5;`

func TestUpgradePreservesQuotesAndAddsPeerReads(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.db.Exec(revertOutgoingReads + `
        INSERT INTO chats(provider,id,title) VALUES ('whatsapp','room','Test');
        INSERT INTO messages(provider,chat,id,sender,body,ts,outgoing,unread,reply_id,edited)
        VALUES ('whatsapp','room','1','Ada','testo originale',42,0,1,'',0),
               ('whatsapp','room','2','Tu','risposta',50,1,0,'1',1);`)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	err = store.Apply(Event{Provider: "whatsapp", Read: &OutgoingRead{ChatID: "room", MessageIDs: []string{"2"}, ReadAt: 71}})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := store.Messages("whatsapp", "room")
	if err != nil || len(rows) != 2 || rows[1].ReplyTo == nil || rows[1].ReplyTo.Text != "testo originale" || !rows[1].Edited || !rows[1].LastSent || rows[1].LastReadAt != 71 {
		t.Fatalf("after upgrade from v5: %+v %v", rows, err)
	}
}

func TestUpgradeFromLocalTelegramReads(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Recreate the previous schema, including locally read, newest-first history.
	_, err = store.db.Exec(revertOutgoingReads + `
        DROP TRIGGER message_quoted;
        ALTER TABLE messages DROP COLUMN reply_id;
        ALTER TABLE messages DROP COLUMN reply_sender;
        ALTER TABLE messages DROP COLUMN reply_body;
        DROP TRIGGER message_edited;
        ALTER TABLE messages DROP COLUMN edited;
        DROP INDEX incoming_timeline;
        ALTER TABLE messages DROP COLUMN native_order;
        PRAGMA user_version=2;
        INSERT INTO chats(provider,id,title) VALUES ('telegram','chat:1','Test');
        INSERT INTO messages(provider,chat,id,sender,body,ts,outgoing,unread)
        VALUES ('telegram','chat:1','10','a','new',42,0,0),('telegram','chat:1','9','a','old',42,0,0);`)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	rows, err := store.Chats()
	if err != nil || len(rows) != 1 || rows[0].Preview != "new" || !rows[0].NeedsReadSync || rows[0].ReadPending {
		t.Fatalf("after migration: %+v %v", rows, err)
	}
	if changed, err := store.ReadThrough("telegram", "chat:1", "10"); !changed || err != nil {
		t.Fatal(err)
	}
	batch, err := store.receiptBatch("telegram", "chat:1")
	if err != nil || len(batch) != 1 || batch[0].ID != "10" {
		t.Fatalf("wrong migrated receipt: %+v %v", batch, err)
	}
}
