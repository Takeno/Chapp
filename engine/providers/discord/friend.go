package discord

import (
	"context"
	"errors"

	"chapp/core"
)

// Pin an operation to one authenticated session and one confirmed DM. Never
// return a delayed response after a disconnect, account switch or revocation.
func (p *Provider) allowedSession(s *session, id string) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.live == s && s != nil && s.ctx.Err() == nil && s.dir.peer(id) != ""
}

func (p *Provider) withFriendRead(ctx context.Context, id string, fn func(context.Context, *session) error) error {
	p.mu.RLock()
	s := p.live
	var peer string
	if s != nil {
		peer = s.dir.peer(id)
	}
	p.mu.RUnlock()
	if peer == "" || s.ctx.Err() != nil {
		return errNoFriend
	}
	op, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	err := fn(op, s)
	if errors.Is(err, errUnauthorized) {
		s.invalidate(err)
		return err
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.live != s || s.ctx.Err() != nil || s.dir.peer(id) != peer {
		return errNoFriend
	}
	return err
}

// A cached friendship alone never authorizes an outbound action.
func (p *Provider) withFriendWrite(ctx context.Context, id string, fn func(context.Context, *session) error) error {
	return p.withFriendRead(ctx, id, func(op context.Context, s *session) error {
		p.mu.RLock()
		peer := s.dir.peer(id)
		p.mu.RUnlock()
		if peer == "" {
			return errNoFriend
		}
		confirmed, err := p.api.friend(op, s.token, peer)
		if err != nil {
			return err
		}
		p.mu.Lock()
		if !confirmed && p.live == s {
			delete(s.dir.friends, peer)
			delete(s.dir.avatars, peer)
			s.emit(core.Event{})
		}
		allowed := p.live == s && s.ctx.Err() == nil && s.dir.peer(id) == peer
		p.mu.Unlock()
		if !allowed {
			return errNoFriend
		}
		return fn(op, s)
	})
}

// The user session reads history around an ID. Discord can return a neighbor
// for deleted messages, so validate both the exact ID and the DM again.
func (p *Provider) fetchMessage(ctx context.Context, s *session, chatID, messageID string) (message, error) {
	if !validID(chatID) || !validID(messageID) || !p.allowedSession(s, chatID) {
		return message{}, errNoFriend
	}
	var page []message
	if err := p.api.request(ctx, s.token, "GET", "/channels/"+chatID+"/messages?limit=1&around="+messageID, nil, &page); err != nil {
		return message{}, err
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.live != s || s.ctx.Err() != nil || s.dir.peer(chatID) == "" {
		return message{}, errNoFriend
	}
	for _, m := range page {
		if m.ID == messageID && m.ChannelID == chatID && s.dir.accepts(m) && (m.Type == 0 || m.Type == 19) {
			return m, nil
		}
	}
	return message{}, errUnavailable
}
