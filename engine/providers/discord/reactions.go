package discord

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"time"

	"chapp/core"
)

type reactionEmoji struct {
	ID, Name string
}

func (e reactionEmoji) unicode() string {
	if e.ID != "" {
		return ""
	}
	return core.CanonicalReaction(e.Name)
}

type reaction struct {
	Emoji        reactionEmoji
	Count        int
	Me           bool
	CountDetails *struct {
		Normal int
	} `json:"count_details"`
}

func (r reaction) normalCount() int {
	if r.CountDetails != nil {
		return r.CountDetails.Normal
	}
	return r.Count
}

func (m message) reactionSnapshot(asOf time.Time) core.ReactionUpdate {
	summary := make([]core.Reaction, 0, len(m.Reactions))
	for _, r := range m.Reactions {
		if value, count := r.Emoji.unicode(), r.normalCount(); value != "" && count > 0 {
			summary = append(summary, core.Reaction{Emoji: value, Count: count, Mine: r.Me})
		}
	}
	return core.ReactionUpdate{ChatID: m.ChannelID, MessageID: m.ID, Summary: summary, AsOf: asOf}
}

type messageTarget struct{ chat, id string }

// Discord stores multiple reactions per user. The legacy core command replaces
// our normal Unicode selections. The targeted command only edits one slot.
func (p *Provider) SetReaction(ctx context.Context, original core.Message, value string) (*core.ReactionUpdate, error) {
	emoji := core.CanonicalReaction(value)
	if value != "" && emoji == "" {
		return nil, errors.New("Scegli una sola emoji per la reazione")
	}
	return p.withReactionWrite(ctx, original, func(ctx context.Context, s *session, target messageTarget) (*core.ReactionUpdate, error) {
		asOf := time.Now()
		m, err := p.fetchMessage(ctx, s, target.chat, target.id)
		if err != nil {
			return nil, err
		}
		hasTarget := false
		var obsolete []string
		for _, r := range m.Reactions {
			if current := r.Emoji.unicode(); r.Me && r.normalCount() > 0 && current != "" {
				if current == emoji {
					hasTarget = true
				} else {
					obsolete = append(obsolete, r.Emoji.Name)
				}
			}
		}
		add := emoji != "" && !hasTarget
		if !add && len(obsolete) == 0 {
			update := m.reactionSnapshot(asOf)
			return &update, nil
		}
		if add {
			if err := p.writeReaction(ctx, s, target, emoji, false); err != nil {
				return nil, err
			}
		}
		for _, previous := range obsolete {
			if err := p.writeReaction(ctx, s, target, previous, true); err != nil {
				return nil, err
			}
		}
		return p.fetchReactionSnapshot(ctx, s, target)
	})
}

func (p *Provider) ToggleReaction(ctx context.Context, original core.Message, value string, remove bool) (*core.ReactionUpdate, error) {
	emoji := core.CanonicalReaction(value)
	if emoji == "" {
		return nil, errors.New("Scegli una sola emoji per la reazione")
	}
	return p.withReactionWrite(ctx, original, func(ctx context.Context, s *session, target messageTarget) (*core.ReactionUpdate, error) {
		if err := p.writeReaction(ctx, s, target, emoji, remove); err != nil {
			return nil, err
		}
		return p.fetchReactionSnapshot(ctx, s, target)
	})
}

func (p *Provider) withReactionWrite(ctx context.Context, m core.Message, change func(context.Context, *session, messageTarget) (*core.ReactionUpdate, error)) (*core.ReactionUpdate, error) {
	if !validID(m.ChatID) || !validID(m.ID) {
		return nil, errNoFriend
	}
	target := messageTarget{chat: m.ChatID, id: m.ID}
	var update *core.ReactionUpdate
	err := p.withFriendWrite(ctx, target.chat, func(ctx context.Context, s *session) error {
		var err error
		update, err = change(ctx, s, target)
		if err != nil {
			// A replacement can fail after modifying some selections. Read
			// the result through the same queue that handles Gateway echoes.
			p.mu.Lock()
			if p.live == s && s.ctx.Err() == nil && s.dir.peer(target.chat) != "" &&
				(errors.Is(err, errUnavailable) || errors.Is(err, errSlowDown) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
				s.reactionRefresh.enqueue(target, false)
			}
			p.mu.Unlock()
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return update, nil
}

func (p *Provider) writeReaction(ctx context.Context, s *session, target messageTarget, emoji string, remove bool) error {
	if !p.allowedSession(s, target.chat) {
		return errNoFriend
	}
	path := "/channels/" + target.chat + "/messages/" + target.id + "/reactions/" + url.PathEscape(emoji)
	if remove {
		// Personal accounts include the normal (0) reaction type in this route.
		return p.api.request(ctx, s.token, http.MethodDelete, path+"/0/@me", nil, nil)
	}
	return p.api.request(ctx, s.token, http.MethodPut, path+"/@me?type=0", nil, nil)
}

func (p *Provider) fetchReactionSnapshot(ctx context.Context, s *session, target messageTarget) (*core.ReactionUpdate, error) {
	asOf := time.Now()
	m, err := p.fetchMessage(ctx, s, target.chat, target.id)
	if err != nil {
		return nil, err
	}
	update := m.reactionSnapshot(asOf)
	return &update, nil
}

type reactionDispatch struct {
	ChannelID       string `json:"channel_id"`
	MessageID       string `json:"message_id"`
	GuildID         string `json:"guild_id"`
	UserID          string `json:"user_id"`
	MessageAuthorID string `json:"message_author_id"`
	Emoji           reactionEmoji
	Type            int
	Burst           bool
}

func (d *directory) reactionTarget(name string, data json.RawMessage) (messageTarget, bool) {
	var r reactionDispatch
	if json.Unmarshal(data, &r) != nil || r.GuildID != "" || !validID(r.MessageID) {
		return messageTarget{}, false
	}
	peer := d.peer(r.ChannelID)
	if peer == "" || (r.MessageAuthorID != "" && r.MessageAuthorID != d.self && r.MessageAuthorID != peer) {
		return messageTarget{}, false
	}
	switch name {
	case "MESSAGE_REACTION_ADD", "MESSAGE_REACTION_REMOVE":
		if (r.UserID != d.self && r.UserID != peer) || r.Burst || r.Type != 0 || r.Emoji.unicode() == "" {
			return messageTarget{}, false
		}
	case "MESSAGE_REACTION_REMOVE_EMOJI":
		if r.Emoji.unicode() == "" {
			return messageTarget{}, false
		}
	}
	return messageTarget{chat: r.ChannelID, id: r.MessageID}, true
}

// Gateway reaction events are deltas, while the core stores complete summaries.
// Coalesce repeated events for one message and fetch the native snapshot away
// from ordered dispatch so a slow request cannot delay relationship revocation.
// The queue and pending map are guarded by Provider.mu.
type reactionRefreshQueue struct {
	requests chan messageTarget
	pending  map[messageTarget]bool // true when an embed update also needs reconciliation
}

func (q *reactionRefreshQueue) enqueue(target messageTarget, media bool) bool {
	if previous, found := q.pending[target]; found {
		q.pending[target] = previous || media
		return true
	}
	select {
	case q.requests <- target:
		q.pending[target] = media
		return true
	default:
		return false
	}
}

func (p *Provider) startMessageRefresh(s *session) {
	p.mu.Lock()
	s.reactionRefresh = reactionRefreshQueue{requests: make(chan messageTarget, 128), pending: make(map[messageTarget]bool)}
	p.mu.Unlock()
	s.history.Go(func() {
		for {
			select {
			case <-s.ctx.Done():
				return
			case target := <-s.reactionRefresh.requests:
				// Let updates to the same target coalesce and pace REST reads.
				if !waitMessageRefresh(s.ctx, 200*time.Millisecond) {
					return
				}
				p.mu.Lock()
				media := s.reactionRefresh.pending[target]
				delete(s.reactionRefresh.pending, target)
				p.mu.Unlock()
				err := p.refreshMessage(s, target, media)
				var retry time.Duration
				switch {
				case errors.Is(err, errSlowDown):
					retry = time.Minute
				case errors.Is(err, errUnavailable):
					retry = time.Second
				}
				if retry > 0 && waitMessageRefresh(s.ctx, retry) {
					_ = p.refreshMessage(s, target, media)
				}
			}
		}
	})
}

func waitMessageRefresh(ctx context.Context, delay time.Duration) bool {
	t := time.NewTimer(delay)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func (p *Provider) refreshMessage(s *session, target messageTarget, media bool) error {
	return p.withFriendRead(s.ctx, target.chat, func(ctx context.Context, current *session) error {
		if current != s {
			return errNoFriend
		}
		asOf := time.Now()
		m, err := p.fetchMessage(ctx, s, target.chat, target.id)
		if err != nil {
			return err
		}
		p.mu.RLock()
		defer p.mu.RUnlock()
		if p.live != s || s.ctx.Err() != nil {
			return errNoFriend
		}
		if msg, ok := s.dir.convert(m); ok {
			update := m.reactionSnapshot(asOf)
			update.StageEarly = true
			event := core.Event{Reactions: []core.ReactionUpdate{update}}
			if media && msg.Media != nil {
				event.Message = &msg
				event.History = true
			}
			s.emit(event)
		}
		return nil
	})
}
