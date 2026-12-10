package discord

import (
	"context"
	"errors"
	"unicode/utf16"

	"chapp/core"
)

func (p *Provider) write(ctx context.Context, id, text, editID string, reply *core.Message) (core.Message, error) {
	var zero core.Message
	if len(utf16.Encode([]rune(text))) > 2000 {
		return zero, errors.New("Il messaggio Discord può contenere al massimo 2000 caratteri.")
	}
	p.mu.RLock()
	s := p.live
	var peer string
	if s != nil {
		peer = s.dir.peer(id)
	}
	p.mu.RUnlock()
	if peer == "" || s.ctx.Err() != nil {
		return zero, errNoFriend
	}
	body := map[string]any{"content": text, "allowed_mentions": map[string]any{"parse": []string{}, "replied_user": false}}
	method, path := "POST", "/channels/"+id+"/messages"
	if editID != "" {
		if !validID(editID) {
			return zero, errNoFriend
		}
		method, path = "PATCH", path+"/"+editID
	}
	if reply != nil {
		if !validID(reply.ID) || reply.ChatID != id {
			return zero, errNoFriend
		}
		body["message_reference"] = map[string]string{"message_id": reply.ID, "channel_id": id}
	}
	op, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	friend, err := p.api.friend(op, s.token, peer)
	if err != nil {
		if errors.Is(err, errUnauthorized) {
			s.invalidate(err)
		}
		return zero, err
	}
	p.mu.Lock()
	if !friend && p.live == s {
		delete(s.dir.friends, peer)
		s.emit(core.Event{})
	}
	allowed := p.live == s && s.ctx.Err() == nil && s.dir.peer(id) == peer
	p.mu.Unlock()
	if !allowed {
		return zero, errNoFriend
	}
	var m message
	if err := p.api.request(op, s.token, method, path, body, &m); err != nil {
		if errors.Is(err, errUnauthorized) {
			s.invalidate(err)
		}
		return zero, err
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	msg, ok := s.dir.convert(m)
	if !ok || p.live != s || !msg.Outgoing || msg.ChatID != id || (editID != "" && m.ID != editID) {
		return zero, errUnavailable
	}
	return msg, nil
}

func (p *Provider) Send(ctx context.Context, id, text string, reply *core.Message) (core.Message, error) {
	return p.write(ctx, id, text, "", reply)
}

func (p *Provider) Edit(ctx context.Context, m core.Message, text string) error {
	if !m.Outgoing || !validID(m.ID) {
		return errNoFriend
	}
	_, err := p.write(ctx, m.ChatID, text, m.ID, nil)
	return err
}

// Do not send background writes to Discord. Read state and mutes stay in the
// local inbox. Remote typing is displayed but no typing signal is sent.
func (*Provider) MarkRead(ctx context.Context, _ string, _ []core.Message) error { return ctx.Err() }

func (*Provider) SetMute(ctx context.Context, _ string, _ int64) error { return ctx.Err() }

func (*Provider) SetTyping(ctx context.Context, _ string, _ bool) error { return ctx.Err() }

func (*Provider) SetReaction(context.Context, core.Message, string) (*core.ReactionUpdate, error) {
	return nil, errors.New("Le reazioni Discord non sono disponibili.")
}
