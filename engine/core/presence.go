package core

import (
	"context"
	"errors"
	"sort"
	"time"
)

// Providers that need a global presence for typing can implement this capability.
type AvailabilityProvider interface {
	SetAvailable(context.Context, bool) error
}

// Each IPC connection contributes at most one foreground window. The last one
// to leave returns the resident account to its background status.
func (e *Engine) Foreground(ctx context.Context, active bool) {
	e.foregroundMu.Lock()
	defer e.foregroundMu.Unlock()
	if active {
		e.foreground++
		if e.foreground != 1 {
			return
		}
	} else {
		if e.foreground == 0 {
			return
		}
		e.foreground--
		if e.foreground != 0 {
			return
		}
	}
	for _, p := range e.providers {
		if provider, ok := p.(AvailabilityProvider); ok {
			op, cancel := context.WithTimeout(ctx, 3*time.Second)
			_ = provider.SetAvailable(op, active)
			cancel()
		}
	}
}

type chatKey struct{ provider, chat string }
type participant struct {
	name   string
	expiry *time.Timer
}

const typingLifetime = 7 * time.Second

// Typing is deliberately ephemeral: refresh the expiry on each composing event,
// notify only on visible changes, and never write presence into the chat history.
func (e *Engine) typingLocked(provider string, event Typing) bool {
	key := chatKey{provider, event.ChatID}
	people := e.composers[key]
	old := people[event.SenderID]
	if old != nil {
		old.expiry.Stop()
	}
	if !event.Active {
		delete(people, event.SenderID)
		if len(people) == 0 {
			delete(e.composers, key)
		}
		return old != nil
	}
	if people == nil {
		people = make(map[string]*participant)
		e.composers[key] = people
	}
	current := &participant{name: event.Sender}
	people[event.SenderID] = current
	current.expiry = time.AfterFunc(typingLifetime, func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.composers[key][event.SenderID] == current {
			delete(people, event.SenderID)
			if len(people) == 0 {
				delete(e.composers, key)
			}
			e.notifyLocked()
		}
	})
	return old == nil || old.name != current.name
}

func (e *Engine) clearTypingLocked(provider string) {
	for key, people := range e.composers {
		if key.provider == provider {
			for _, person := range people {
				person.expiry.Stop()
			}
			delete(e.composers, key)
		}
	}
}

func (e *Engine) decorateLocked(chats []ChatRow) {
	for i := range chats {
		c := &chats[i]
		c.NeedsReadSync = c.NeedsReadSync && e.providers[c.Provider] != nil
		for _, person := range e.composers[chatKey{c.Provider, c.ID}] {
			c.Typing = append(c.Typing, person.name)
		}
		sort.Strings(c.Typing)
	}
}

func (e *Engine) setTyping(ctx context.Context, req Request) error {
	if req.Active == nil {
		return errors.New("Stato di digitazione mancante")
	}
	if !e.ready(req.Provider) {
		return nil
	}
	op, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return e.providers[req.Provider].SetTyping(op, req.ChatID, *req.Active)
}
