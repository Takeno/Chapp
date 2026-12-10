package core

import (
	"context"
	"errors"
	"log"
	"time"
)

// ReadThrough clears local unread markers and enqueues their receipts in
// one statement. Also sync the last incoming message of locally read history,
// even when the visible boundary itself is an outgoing reply.
func (s *Store) ReadThrough(provider, id, through string) (bool, error) {
	if through == "" {
		return false, errors.New("Indica l’ultimo messaggio visibile")
	}
	res, err := s.db.Exec(`
        WITH boundary AS (
            SELECT ts,native_order,rowid AS seq FROM messages
            WHERE provider=?1 AND chat=?2 AND id=?3
        ), last_incoming AS (
            SELECT rowid AS seq FROM messages
            WHERE provider=?1 AND chat=?2 AND outgoing=0
              AND (ts,native_order,rowid) <= (SELECT ts,native_order,seq FROM boundary)
            ORDER BY ts DESC,native_order DESC,rowid DESC LIMIT 1
        )
        UPDATE messages SET unread=0,receipt_state=1
        WHERE provider=?1 AND chat=?2 AND outgoing=0
          AND (ts,native_order,rowid) <= (SELECT ts,native_order,seq FROM boundary)
          AND (unread=1 OR (receipt_state=0 AND rowid=(SELECT seq FROM last_incoming)))`,
		provider, id, through)
	if err != nil {
		return false, err
	}
	count, err := res.RowsAffected()
	return count > 0, err
}

func (s *Store) pendingChats(provider string) ([]string, error) {
	rows, err := s.db.Query("SELECT DISTINCT chat FROM messages WHERE provider=? AND receipt_state=1", provider)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var chats []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		chats = append(chats, id)
	}
	return chats, rows.Err()
}

func (s *Store) receiptBatch(provider, chat string) ([]Message, error) {
	rows, err := s.db.Query(`SELECT id,chat,ts,sender_id,native_chat FROM messages
		WHERE provider=? AND chat=? AND receipt_state=1 ORDER BY ts,native_order,rowid LIMIT 256`, provider, chat)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var batch []Message
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.ID, &m.ChatID, &m.Time, &m.SenderID, &m.NativeChatID); err != nil {
			return nil, err
		}
		batch = append(batch, m)
	}
	return batch, rows.Err()
}

// Only clear acknowledged IDs. The UI may have read another batch while
// the network call was in flight.
func (s *Store) acknowledge(provider string, batch []Message) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare("UPDATE messages SET receipt_state=2 WHERE provider=? AND chat=? AND id=?")
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, m := range batch {
		if _, err = stmt.Exec(provider, m.ChatID, m.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (e *Engine) flushChat(ctx context.Context, name, chat string, reader ReadProvider) error {
	for e.ready(name) && ctx.Err() == nil {
		batch, err := e.store.receiptBatch(name, chat)
		if err != nil || len(batch) == 0 {
			return err
		}
		attempt, cancel := context.WithTimeout(ctx, 20*time.Second)
		err = reader.MarkRead(attempt, chat, batch)
		cancel()
		if err != nil {
			return err
		}
		if err = e.store.acknowledge(name, batch); err != nil {
			return err
		}
		e.notify()
	}
	return nil
}

// One writer per account serializes multi-device app-state patches. Notifications
// wake an idle writer after a read or reconnect. Offline work survives a restart.
func (e *Engine) syncReads(ctx context.Context, name string, reader ReadProvider) {
	delay := time.Second
	var retry <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-e.readWake[name]:
		case <-retry:
		}
		retry = nil
		if !e.ready(name) {
			continue
		}
		chats, err := e.store.pendingChats(name)
		for _, chat := range chats {
			err = errors.Join(err, e.flushChat(ctx, name, chat, reader))
		}
		if err != nil && ctx.Err() == nil {
			log.Printf("%s: sincronizzazione letture in sospeso", name)
			retry = time.After(delay)
			delay = min(delay*2, time.Minute)
		} else {
			delay = time.Second
		}
	}
}
