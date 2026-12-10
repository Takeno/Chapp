package core

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"time"
)

// Each provider's inbox belongs to its bound account. Mutes can arrive before
// their corresponding chats, so they have no foreign key to the chat table.
const chatSettingsSchema = `
	CREATE TABLE IF NOT EXISTS chat_mutes (
		provider TEXT NOT NULL, chat TEXT NOT NULL, muted_until INTEGER NOT NULL,
		PRIMARY KEY(provider,chat)
	);
	CREATE TABLE IF NOT EXISTS chat_pins (
		provider TEXT NOT NULL, chat TEXT NOT NULL,
		PRIMARY KEY(provider,chat), FOREIGN KEY(provider,chat) REFERENCES chats(provider,id) ON DELETE CASCADE
	);
	DELETE FROM chat_mutes WHERE muted_until > 0 AND muted_until <= unixepoch();
`

const joinActiveMute = `LEFT JOIN chat_mutes s ON s.provider=c.provider AND s.chat=c.id
	AND (s.muted_until=-1 OR s.muted_until>unixepoch())`

func validMute(update *MuteUpdate) bool {
	return update != nil && update.ChatID != "" && update.Until >= -1
}

func applyMute(tx *sql.Tx, event Event) (bool, error) {
	update := event.Mute
	if !validMute(update) {
		return false, nil
	}
	var result sql.Result
	var err error
	if update.Until != -1 && update.Until <= time.Now().Unix() {
		result, err = tx.Exec("DELETE FROM chat_mutes WHERE provider=? AND chat=?", event.Provider, update.ChatID)
	} else {
		result, err = tx.Exec(`INSERT INTO chat_mutes(provider,chat,muted_until) VALUES(?,?,?)
			ON CONFLICT(provider,chat) DO UPDATE SET muted_until=excluded.muted_until
			WHERE chat_mutes.muted_until<>excluded.muted_until`, event.Provider, update.ChatID, update.Until)
	}
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count > 0, err
}

type muteWrite struct {
	done          chan struct{}
	nativeUpdated bool
}

// A provider can emit during SetMute. Keep its events authoritative and
// serialize client writes to the same chat without locking around network I/O.
func (e *Engine) applyProviderEvent(event Event) (*IncomingMessage, bool, error) {
	if !validMute(event.Mute) {
		return e.store.applyEvent(event, true)
	}
	e.muteMu.Lock()
	defer e.muteMu.Unlock()
	incoming, changed, err := e.store.applyEvent(event, true)
	if pending := e.muteWrites[chatKey{event.Provider, event.Mute.ChatID}]; err == nil && pending != nil {
		pending.nativeUpdated = true
	}
	return incoming, changed, err
}

func (e *Engine) beginMuteWrite(ctx context.Context, key chatKey) (*muteWrite, error) {
	for ctx.Err() == nil {
		e.muteMu.Lock()
		if pending := e.muteWrites[key]; pending != nil {
			e.muteMu.Unlock()
			select {
			case <-pending.done:
			case <-ctx.Done():
			}
			continue
		}
		write := &muteWrite{done: make(chan struct{})}
		e.muteWrites[key] = write
		e.muteMu.Unlock()
		return write, nil
	}
	return nil, ctx.Err()
}

func (e *Engine) setMute(ctx context.Context, p Provider, req Request) error {
	// Telegram reserves MaxInt32 for an indefinite mute, represented here as -1.
	if req.MutedUntil == nil || *req.MutedUntil < -1 || *req.MutedUntil >= math.MaxInt32 {
		return errors.New("Durata di silenziamento non valida")
	}
	until := *req.MutedUntil
	key := chatKey{req.Provider, req.ChatID}
	write, err := e.beginMuteWrite(ctx, key)
	if err != nil {
		return err
	}
	defer func() {
		e.muteMu.Lock()
		delete(e.muteWrites, key)
		close(write.done)
		e.muteMu.Unlock()
	}()
	if until > 0 && until <= time.Now().Unix() {
		return errors.New("La scadenza del silenziamento deve essere futura")
	}
	if !e.ready(req.Provider) {
		return errors.New("Collega l’account per modificare le notifiche")
	}
	if err := p.SetMute(ctx, req.ChatID, until); err != nil {
		return err
	}

	e.muteMu.Lock()
	defer e.muteMu.Unlock()
	if write.nativeUpdated {
		return nil
	}
	event := Event{Provider: req.Provider, Mute: &MuteUpdate{ChatID: req.ChatID, Until: until}}
	_, changed, err := e.store.applyEvent(event, false)
	if err != nil {
		return fmt.Errorf("Notifiche aggiornate sul servizio, aggiornamento locale fallito: %w", err)
	}
	if changed {
		e.notify()
	}
	return nil
}

func (e *Engine) setPinned(ctx context.Context, req Request) error {
	if req.Active == nil {
		return errors.New("Indica se fissare la conversazione")
	}
	query := "DELETE FROM chat_pins WHERE provider=? AND chat=?"
	if *req.Active {
		query = "INSERT INTO chat_pins(provider,chat) VALUES(?,?) ON CONFLICT(provider,chat) DO NOTHING"
	}
	result, err := e.store.db.ExecContext(ctx, query, req.Provider, req.ChatID)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if changed > 0 {
		e.notify()
	}
	return err
}
