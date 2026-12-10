package discord

import (
	"context"
	"errors"
	"unicode/utf16"

	"chapp/core"
)

type outgoing struct {
	text, editID, stickerID string
	reply                   *core.Message
	media                   *core.Media
	data                    []byte
}

func (p *Provider) write(ctx context.Context, id string, out outgoing) (core.Message, error) {
	if len(utf16.Encode([]rune(out.text))) > 2000 {
		return core.Message{}, errors.New("Il messaggio Discord può contenere al massimo 2000 caratteri.")
	}
	body := map[string]any{"content": out.text, "allowed_mentions": map[string]any{"parse": []string{}, "replied_user": false}}
	method, path := "POST", "/channels/"+id+"/messages"
	if out.editID != "" {
		if !validID(out.editID) {
			return core.Message{}, errNoFriend
		}
		method, path = "PATCH", path+"/"+out.editID
	}
	if reply := out.reply; reply != nil {
		if !validID(reply.ID) || reply.ChatID != id {
			return core.Message{}, errNoFriend
		}
		body["message_reference"] = map[string]string{"message_id": reply.ID, "channel_id": id}
	}
	if out.stickerID != "" {
		body["sticker_ids"] = []string{out.stickerID}
	}
	var msg core.Message
	err := p.withFriendWrite(ctx, id, func(op context.Context, s *session) error {
		var m message
		var err error
		if out.media != nil {
			err = p.api.upload(op, s.token, path, body, *out.media, out.data, &m)
		} else {
			err = p.api.request(op, s.token, method, path, body, &m)
		}
		if err != nil {
			return err
		}
		p.mu.RLock()
		defer p.mu.RUnlock()
		confirmed, ok := s.dir.convert(m)
		if !ok || !confirmed.Outgoing || confirmed.ChatID != id || (out.editID != "" && m.ID != out.editID) || (out.media != nil && confirmed.Media == nil) || (out.stickerID != "" && nativeStickerID(confirmed.Media) != out.stickerID) {
			return errUnavailable
		}
		msg = confirmed
		return nil
	})
	if err != nil {
		return core.Message{}, err
	}
	return msg, nil
}

func (p *Provider) Send(ctx context.Context, id, text string, reply *core.Message) (core.Message, error) {
	return p.write(ctx, id, outgoing{text: text, reply: reply})
}

func (p *Provider) Edit(ctx context.Context, m core.Message, text string) error {
	if !m.Outgoing || !validID(m.ID) {
		return errNoFriend
	}
	_, err := p.write(ctx, m.ChatID, outgoing{text: text, editID: m.ID})
	return err
}

// Do not send background writes to Discord. Read state and mutes stay in the
// local inbox. Remote typing is displayed but no typing signal is sent.
func (*Provider) MarkRead(ctx context.Context, _ string, _ []core.Message) error { return ctx.Err() }

func (*Provider) SetMute(ctx context.Context, _ string, _ int64) error { return ctx.Err() }

func (*Provider) SetTyping(ctx context.Context, _ string, _ bool) error { return ctx.Err() }
