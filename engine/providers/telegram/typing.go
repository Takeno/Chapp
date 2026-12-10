package telegram

import (
	"context"
	"errors"

	"chapp/core"
	"github.com/gotd/td/tg"
)

func (c *connection) registerTyping(dispatcher tg.UpdateDispatcher) {
	dispatcher.OnUserTyping(func(ctx context.Context, entities tg.Entities, update *tg.UpdateUserTyping) error {
		peer := &tg.PeerUser{UserID: update.UserID}
		c.publishTyping(ctx, entities, peer, peer, update.Action)
		return nil
	})
	dispatcher.OnChatUserTyping(func(ctx context.Context, entities tg.Entities, update *tg.UpdateChatUserTyping) error {
		c.publishTyping(ctx, entities, &tg.PeerChat{ChatID: update.ChatID}, update.FromID, update.Action)
		return nil
	})
	dispatcher.OnChannelUserTyping(func(ctx context.Context, entities tg.Entities, update *tg.UpdateChannelUserTyping) error {
		c.publishTyping(ctx, entities, &tg.PeerChannel{ChannelID: update.ChannelID}, update.FromID, update.Action)
		return nil
	})
}

func (c *connection) publishTyping(ctx context.Context, entities tg.Entities, peer, sender tg.PeerClass, action tg.SendMessageActionClass) {
	if update := c.typingUpdate(ctx, c.client.ID(), entities, peer, sender, action); update != nil {
		c.publish(core.Event{Typing: update})
	}
}

func (c *connection) typingUpdate(ctx context.Context, self int64, entities tg.Entities, peer, sender tg.PeerClass, action tg.SendMessageActionClass) *core.Typing {
	if user, ok := sender.(*tg.PeerUser); ok && user.UserID == self {
		return nil
	}
	chat, from := chatID(peer), chatID(sender)
	if chat == "" || from == "" {
		return nil
	}
	var active bool
	switch action.(type) {
	case *tg.SendMessageTypingAction:
		active = true
	case *tg.SendMessageCancelAction:
	default:
		return nil
	}
	name := c.name(ctx, entities, sender)
	if name == "" {
		name = "Qualcuno"
	}
	return &core.Typing{ChatID: chat, SenderID: from, Sender: name, Active: active}
}

func (p *Provider) SetTyping(ctx context.Context, id string, active bool) error {
	conn, peer, err := p.connectedPeer(ctx, id)
	if err != nil {
		return err
	}
	if _, self := peer.(*tg.InputPeerSelf); self {
		return nil
	}
	var action tg.SendMessageActionClass = &tg.SendMessageCancelAction{}
	if active {
		action = &tg.SendMessageTypingAction{}
	}
	ok, err := conn.client.API().MessagesSetTyping(ctx, &tg.MessagesSetTypingRequest{Peer: peer, Action: action})
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("Telegram non ha aggiornato lo stato di digitazione")
	}
	return nil
}
