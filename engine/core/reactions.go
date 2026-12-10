package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"chapp/core/internal/emoji"
)

type reactionKey struct{ provider, chat, id string }

// CanonicalReaction returns the fully qualified spelling of a single Unicode emoji.
// It returns an empty string for invalid input.
func CanonicalReaction(value string) string { return emoji.Canonical(value) }

// Serialize concurrent clients on the same target, without holding the
// engine mutex across a network call or blocking unrelated conversations.
func (e *Engine) beginReaction(ctx context.Context, key reactionKey) (func(), error) {
	for {
		e.mu.Lock()
		pending := e.reacting[key]
		if pending == nil {
			done := make(chan struct{})
			e.reacting[key] = done
			e.mu.Unlock()
			return func() {
				e.mu.Lock()
				delete(e.reacting, key)
				close(done)
				e.mu.Unlock()
			}, nil
		}
		e.mu.Unlock()
		select {
		case <-pending:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (e *Engine) react(ctx context.Context, p Provider, req Request) error {
	if req.Emoji == nil || req.MessageID == "" {
		return errors.New("Indica il messaggio e la reazione")
	}
	value := emoji.Canonical(*req.Emoji)
	if value == "" && *req.Emoji != "" {
		return errors.New("Scegli una sola emoji per la reazione")
	}
	toggle := req.RemoveReaction != nil
	if toggle && value == "" {
		return errors.New("Indica l’emoji della reazione")
	}
	finish, err := e.beginReaction(ctx, reactionKey{req.Provider, req.ChatID, req.MessageID})
	if err != nil {
		return err
	}
	defer finish()
	if !e.ready(req.Provider) {
		return errors.New("Collega l’account prima di inviare una reazione")
	}
	original, err := e.store.message(req.Provider, req.ChatID, req.MessageID)
	if err != nil {
		return err
	}
	started := time.Now()
	var ack *ReactionUpdate
	if toggle {
		p, ok := p.(ReactionToggleProvider)
		if !ok {
			return errors.New("Questo servizio non supporta la modifica di una singola reazione")
		}
		ack, err = p.ToggleReaction(ctx, original, value, *req.RemoveReaction)
	} else {
		var mine []string
		for _, r := range original.Reactions {
			if r.Mine {
				mine = append(mine, r.Emoji)
			}
		}
		if len(mine) == 1 && mine[0] == value {
			return nil
		}
		ack, err = p.SetReaction(ctx, original, value)
	}
	if err != nil {
		return err
	}
	if toggle && (ack == nil || ack.Summary == nil || ack.KeepMine) {
		return errors.New("Conferma della reazione non valida")
	}
	u := ReactionUpdate{ChatID: original.ChatID, MessageID: original.ID, Mine: true, Emoji: value}
	if ack != nil {
		u = *ack
		if u.ChatID != original.ChatID || u.MessageID != original.ID || (u.Summary == nil && (!u.Mine || emoji.Canonical(u.Emoji) != value)) {
			return errors.New("Conferma della reazione non valida")
		}
		if u.Summary != nil {
			if u.AsOf.IsZero() {
				u.AsOf = started
			}
			if u.KeepMine {
				u.KeepMine = false
				u.Summary = append([]Reaction{}, u.Summary...)
				for i, r := range u.Summary {
					u.Summary[i].Mine = value != "" && emoji.Canonical(r.Emoji) == value
				}
			}
		}
	}
	_, changed, err := e.store.applyEvent(Event{Provider: req.Provider, Reactions: []ReactionUpdate{u}}, false)
	if err != nil {
		return fmt.Errorf("Reazione confermata, aggiornamento locale fallito: %w", err)
	}
	if changed {
		e.notify()
	}
	return nil
}

// A client may refresh a visible page on services with partial push delivery.
// Validate all targets locally, coalesce frequent requests and never poll from
// the resident daemon when no client is viewing the conversation.
func (e *Engine) refreshReactions(ctx context.Context, p Provider, req Request) error {
	source, ok := p.(ReactionRefresher)
	if !ok {
		return nil
	}
	if len(req.MessageIDs) == 0 || len(req.MessageIDs) > 100 {
		return errors.New("Indica da 1 a 100 messaggi della conversazione")
	}
	if !e.ready(req.Provider) {
		return errors.New("Collega l’account per aggiornare le reazioni")
	}
	ids, _ := json.Marshal(req.MessageIDs)
	var count int
	err := e.store.db.QueryRowContext(ctx, `SELECT count(*) FROM messages
		WHERE provider=? AND chat=? AND id IN (SELECT value FROM json_each(?))`, req.Provider, req.ChatID, string(ids)).Scan(&count)
	if err != nil {
		return err
	}
	if count != len(req.MessageIDs) {
		return errors.New("Elenco dei messaggi non valido per questa conversazione")
	}
	now := time.Now()
	key := chatKey{req.Provider, req.ChatID}
	e.mu.Lock()
	for k, until := range e.reactionRefresh {
		if !now.Before(until) {
			delete(e.reactionRefresh, k)
		}
	}
	if _, limited := e.reactionRefresh[key]; limited {
		e.mu.Unlock()
		return nil
	}
	e.reactionRefresh[key] = now.Add(15 * time.Second)
	e.mu.Unlock()
	return source.RefreshReactions(ctx, req.ChatID, req.MessageIDs)
}
