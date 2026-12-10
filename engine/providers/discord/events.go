package discord

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"chapp/core"
)

// Gateway dispatch is ordered. The lock also serializes authorization changes
// with the final check and publication of a REST history page.
func (p *Provider) dispatch(s *session, name string, data json.RawMessage) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.live != s || s.ctx.Err() != nil {
		return nil
	}
	d := s.dir
	switch name {
	case "USER_REQUIRED_ACTION_UPDATE":
		var update struct {
			RequiredAction string `json:"required_action"`
		}
		if json.Unmarshal(data, &update) != nil || update.RequiredAction != "" {
			return errRestricted
		}
	case "RELATIONSHIP_ADD", "RELATIONSHIP_UPDATE", "RELATIONSHIP_REMOVE":
		var r relation
		if json.Unmarshal(data, &r) != nil || !validID(r.id()) {
			return errRestricted
		}
		if name == "RELATIONSHIP_REMOVE" {
			r.Type = 0
		}
		d.relationship(r)
		for id, c := range d.channels {
			if c.peer == r.id() && d.peer(id) != "" {
				chat := d.chat(id)
				s.emit(core.Event{Chat: &chat})
			}
		}
		// Invalidate snapshots even when a revocation produces no new chat row.
		s.emit(core.Event{})
	case "CHANNEL_CREATE", "CHANNEL_UPDATE", "CHANNEL_DELETE":
		var c channel
		if json.Unmarshal(data, &c) != nil || !validID(c.ID) {
			return errRestricted
		}
		wasAllowed := d.peer(c.ID) != ""
		if name == "CHANNEL_DELETE" {
			delete(d.channels, c.ID)
		} else {
			d.channel(c)
		}
		if d.peer(c.ID) != "" {
			chat := d.chat(c.ID)
			s.emit(core.Event{Chat: &chat})
		} else if wasAllowed {
			s.emit(core.Event{})
		}
	case "MESSAGE_CREATE", "MESSAGE_UPDATE":
		var m message
		if json.Unmarshal(data, &m) != nil {
			return nil
		}
		edit := name == "MESSAGE_UPDATE"
		if edit && m.GuildID == "" && validID(m.ID) && d.peer(m.ChannelID) != "" &&
			slices.ContainsFunc(m.Embeds, func(e embed) bool { return e.Type == "gifv" || (e.Type == "image" && e.source(m) != nil) }) {
			if !s.reactionRefresh.enqueue(messageTarget{chat: m.ChannelID, id: m.ID}, true) {
				return errors.New("Discord message refresh queue full")
			}
		}
		if edit && (m.Edited == nil || m.Content == "") {
			return nil
		}
		if msg, ok := d.convert(m); ok {
			event := core.Event{Message: &msg, EditOnly: edit}
			if !edit && len(m.Reactions) != 0 {
				event.Reactions = []core.ReactionUpdate{m.reactionSnapshot(time.Unix(msg.Time, 0))}
			}
			s.emit(event)
		}
	case "MESSAGE_REACTION_ADD", "MESSAGE_REACTION_REMOVE", "MESSAGE_REACTION_REMOVE_ALL", "MESSAGE_REACTION_REMOVE_EMOJI":
		if target, ok := d.reactionTarget(name, data); ok && !s.reactionRefresh.enqueue(target, false) {
			return errors.New("Discord message refresh queue full")
		}
	case "TYPING_START":
		var v struct {
			Channel string `json:"channel_id"`
			Sender  string `json:"user_id"`
			Guild   string `json:"guild_id"`
		}
		if json.Unmarshal(data, &v) == nil && v.Guild == "" && v.Sender != "" && d.peer(v.Channel) == v.Sender {
			s.emit(core.Event{Typing: &core.Typing{ChatID: v.Channel, SenderID: v.Sender, Sender: d.chat(v.Channel).Title, Active: true}})
		}
	}
	return nil
}

// Import only the most recent DMs at startup. Opening any other existing DM
// queues the same bounded fetch, once per connection, outside the IPC reader.
func (p *Provider) startHistory(s *session, chats []core.Chat) {
	p.startMessageRefresh(s)
	p.mu.Lock()
	s.requests = make(chan string, 32)
	s.scheduled = make(map[string]bool)
	p.mu.Unlock()
	for _, chat := range chats[:min(10, len(chats))] {
		p.RequestHistory(chat.ID)
	}
	s.history.Go(func() {
		for {
			select {
			case <-s.ctx.Done():
				return
			case id := <-s.requests:
				if !p.AllowsChat(id) {
					continue
				}
				err := p.loadHistory(s, id)
				if errors.Is(err, errUnauthorized) {
					s.invalidate(err)
					return
				}
				delay := 500 * time.Millisecond
				if errors.Is(err, errSlowDown) {
					delay = time.Minute
				}
				select {
				case <-s.ctx.Done():
					return
				case <-time.After(delay):
				}
			}
		}
	})
}

func (p *Provider) RequestHistory(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.live
	if s == nil || s.ctx.Err() != nil || s.dir.peer(id) == "" || s.scheduled[id] {
		return
	}
	select {
	case s.requests <- id:
		s.scheduled[id] = true
	default:
	}
}

func (p *Provider) loadHistory(s *session, id string) error {
	return p.withFriendRead(s.ctx, id, func(ctx context.Context, current *session) error {
		if current != s {
			return errNoFriend
		}
		asOf := time.Now()
		var page []message
		if err := p.api.request(ctx, s.token, "GET", "/channels/"+id+"/messages?limit=30", nil, &page); err != nil {
			return err
		}
		for j := len(page) - 1; j >= 0; j-- {
			m := page[j]
			if m.ChannelID != id {
				continue
			}
			p.mu.RLock()
			if p.live == s && s.ctx.Err() == nil {
				if msg, ok := s.dir.convert(m); ok {
					s.emit(core.Event{Message: &msg, History: true, Reactions: []core.ReactionUpdate{m.reactionSnapshot(asOf)}})
				}
			}
			p.mu.RUnlock()
		}
		return nil
	})
}
