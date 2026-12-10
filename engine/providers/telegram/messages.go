package telegram

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"chapp/core"
	"github.com/gotd/td/crypto"
	"github.com/gotd/td/tg"
)

func chatID(peer tg.PeerClass) string {
	switch peer := peer.(type) {
	case *tg.PeerUser:
		if peer != nil && peer.UserID > 0 {
			return "user:" + strconv.FormatInt(peer.UserID, 10)
		}
	case *tg.PeerChat:
		if peer != nil && peer.ChatID > 0 {
			return "chat:" + strconv.FormatInt(peer.ChatID, 10)
		}
	case *tg.PeerChannel:
		if peer != nil && peer.ChannelID > 0 {
			return "channel:" + strconv.FormatInt(peer.ChannelID, 10)
		}
	}
	return ""
}

func parseChatID(value string) tg.PeerClass {
	kind, rawID, ok := strings.Cut(value, ":")
	id, err := strconv.ParseInt(rawID, 10, 64)
	if !ok || err != nil || id < 1 || strconv.FormatInt(id, 10) != rawID {
		return nil
	}
	switch kind {
	case "user":
		return &tg.PeerUser{UserID: id}
	case "chat":
		return &tg.PeerChat{ChatID: id}
	case "channel":
		return &tg.PeerChannel{ChannelID: id}
	default:
		return nil
	}
}

func (c *connection) inputPeer(ctx context.Context, peer tg.PeerClass) (tg.InputPeerClass, error) {
	input, err := c.cachedInputPeer(ctx, peer)
	if input != nil || err != nil {
		return input, err
	}
	resolved, err := c.client.Peers().ResolvePeer(ctx, peer)
	if err != nil {
		return nil, err
	}
	return resolved.InputPeer(), nil
}

func (c *connection) cachedInputPeer(ctx context.Context, peer tg.PeerClass) (tg.InputPeerClass, error) {
	self := c.client.ID()
	switch peer := peer.(type) {
	case *tg.PeerUser:
		if peer.UserID == self {
			return &tg.InputPeerSelf{}, nil
		}
		hash, found, err := c.storage.GetUserAccessHash(ctx, self, peer.UserID)
		if err != nil {
			return nil, err
		}
		if found && hash != 0 {
			return &tg.InputPeerUser{UserID: peer.UserID, AccessHash: hash}, nil
		}
	case *tg.PeerChat:
		return &tg.InputPeerChat{ChatID: peer.ChatID}, nil
	case *tg.PeerChannel:
		hash, found, err := c.storage.GetChannelAccessHash(ctx, self, peer.ChannelID)
		if err != nil {
			return nil, err
		}
		if found && hash != 0 {
			return &tg.InputPeerChannel{ChannelID: peer.ChannelID, AccessHash: hash}, nil
		}
	}
	return nil, nil
}

func (c *connection) name(ctx context.Context, entities tg.Entities, peer tg.PeerClass) string {
	switch peer := peer.(type) {
	case *tg.PeerUser:
		cached, _, _ := c.cache.FindUser(ctx, peer.UserID)
		if cached == nil {
			cached = entities.Users[peer.UserID]
		}
		if cached != nil {
			name := strings.TrimSpace(cached.FirstName + " " + cached.LastName)
			if name == "" {
				name = cached.Username
			}
			return name
		}
	case *tg.PeerChat:
		cached, _, _ := c.cache.FindChat(ctx, peer.ChatID)
		if cached == nil {
			cached = entities.Chats[peer.ChatID]
		}
		if cached != nil {
			return cached.Title
		}
	case *tg.PeerChannel:
		cached, _, _ := c.cache.FindChannel(ctx, peer.ChannelID)
		if cached == nil {
			cached = entities.Channels[peer.ChannelID]
		}
		if cached != nil {
			return cached.Title
		}
	}
	return ""
}

func (c *connection) title(ctx context.Context, entities tg.Entities, peer tg.PeerClass) string {
	if user, ok := peer.(*tg.PeerUser); ok && user.UserID == c.client.ID() {
		return "Messaggi salvati"
	}
	return c.name(ctx, entities, peer)
}

func (c *connection) publishMessage(ctx context.Context, entities tg.Entities, value tg.MessageClass, event core.Event) {
	if normalized := c.messageEvent(ctx, entities, value, event); normalized.Message != nil || len(normalized.Reactions) != 0 {
		if message, ok := value.(*tg.Message); ok && normalized.Message != nil && !message.Out && !event.EditOnly {
			c.syncMessageMute(ctx, entities, message.PeerID)
		}
		c.publish(normalized)
	}
}

func (c *connection) messageEvent(ctx context.Context, entities tg.Entities, value tg.MessageClass, event core.Event) core.Event {
	message, ok := value.(*tg.Message)
	if !ok || message == nil || message.ID < 1 {
		return core.Event{}
	}
	id := chatID(message.PeerID)
	if id == "" {
		return core.Event{}
	}
	reactions, hasReactions := message.GetReactions()
	var media *core.Media
	var unsupported *core.UnsupportedMessage
	if attachment := nativeAttachment(message); attachment != nil {
		media = &attachment.media
	} else if message.Date > 0 && !protectedTelegramChat(entities, message.PeerID) {
		unsupported = unsupportedTelegramMedia(message, !event.EditOnly)
	}
	if event.EditOnly && (message.EditDate == 0 || unsupported != nil) {
		// Telegram can deliver reactions as an edit without an edit date.
		// An edit to unsupported media must not replace its placeholder with a caption.
		if hasReactions {
			return core.Event{Reactions: []core.ReactionUpdate{reactionSummary(id, message.ID, reactions)}}
		}
		return core.Event{}
	}
	if media == nil && unsupported == nil && strings.TrimSpace(message.Message) == "" {
		return core.Event{}
	}
	if hasReactions || event.History {
		event.Reactions = append(event.Reactions, reactionSummary(id, message.ID, reactions))
	}
	from := message.FromID
	if from == nil {
		from = message.PeerID
		if message.Out {
			from = &tg.PeerUser{UserID: c.client.ID()}
		}
	}
	c.rememberAvatarHint(entities, from)
	if chatID(from) != id {
		c.rememberAvatarHint(entities, message.PeerID)
	}
	sender := message.PostAuthor
	if sender == "" {
		sender = c.name(ctx, entities, from)
	}
	if message.Out {
		sender = "Tu"
	}
	if sender == "" {
		sender = c.title(ctx, entities, message.PeerID)
	}
	if sender == "" {
		sender = "Telegram"
	}
	event.Message = &core.Message{
		ID: strconv.Itoa(message.ID), Sequence: message.ID, ChatID: id, Text: message.Message, SenderID: chatID(from),
		Sender: sender, Time: int64(message.Date), Outgoing: message.Out, Edited: event.EditOnly || message.EditDate > 0,
		ReplyTo: replyQuote(message, id), Media: media, Unsupported: unsupported,
	}
	if !event.History && !event.EditOnly {
		if title := c.title(ctx, entities, message.PeerID); title != "" {
			event.Chat = &core.Chat{ID: id, Title: title}
		}
	}
	return event
}

func (p *Provider) connectedPeer(ctx context.Context, id string) (*connection, tg.InputPeerClass, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	p.mu.Lock()
	conn := p.connection
	p.mu.Unlock()
	if conn == nil {
		return nil, nil, errors.New("Telegram non è connesso")
	}
	select {
	case <-conn.client.Done():
		return nil, nil, errors.New("Telegram non è connesso")
	default:
	}
	native := parseChatID(id)
	if native == nil {
		return nil, nil, errors.New("Conversazione Telegram non valida")
	}
	peer, err := conn.inputPeer(ctx, native)
	if err != nil {
		return conn, nil, fmt.Errorf("Apertura della conversazione Telegram: %w", err)
	}
	return conn, peer, nil
}

func (p *Provider) Send(ctx context.Context, id, text string, replyTo *core.Message) (core.Message, error) {
	reply, err := replyTarget(id, replyTo)
	if err != nil {
		return core.Message{}, err
	}
	conn, peer, err := p.connectedPeer(ctx, id)
	if err != nil {
		return core.Message{}, err
	}
	randomID, err := crypto.RandInt64(rand.Reader)
	if err != nil {
		return core.Message{}, err
	}
	request := &tg.MessagesSendMessageRequest{Peer: peer, RandomID: randomID, Message: text}
	if reply != nil {
		request.SetReplyTo(reply)
	}
	result, err := conn.client.API().MessagesSendMessage(ctx, request)
	if err != nil {
		return core.Message{}, fmt.Errorf("Invio a Telegram: %w", err)
	}
	return conn.confirmSend(ctx, result, id, text, randomID)
}

func (c *connection) confirmSend(ctx context.Context, result tg.UpdatesClass, id, text string, randomID int64) (core.Message, error) {
	// An RPC result carries its own state changes, including pts for short sends.
	// The send has succeeded even if the update manager is already shutting down.
	_ = c.client.Updates().Handle(ctx, result)
	msgID, date, native := sentMessageDetails(result, id, randomID)
	if msgID <= 0 {
		return core.Message{}, errors.New("Telegram ha accettato il messaggio senza restituire un identificativo")
	}
	if date == 0 {
		date = time.Now().Unix()
	}
	message := core.Message{ID: strconv.Itoa(msgID), Sequence: msgID, ChatID: id, Sender: "Tu", Text: text, Time: date, Outgoing: true}
	if attachment := nativeAttachment(&tg.Message{Media: native}); attachment != nil {
		message.Media = &attachment.media
	}
	return message, nil
}

func sentMessageDetails(result tg.UpdatesClass, id string, randomID int64) (int, int64, tg.MessageMediaClass) {
	var updates []tg.UpdateClass
	var date int64
	switch result := result.(type) {
	case *tg.UpdateShortSentMessage:
		return result.ID, int64(result.Date), result.Media
	case *tg.Updates:
		updates, date = result.Updates, int64(result.Date)
	case *tg.UpdatesCombined:
		updates, date = result.Updates, int64(result.Date)
	case *tg.UpdateShort:
		updates, date = []tg.UpdateClass{result.Update}, int64(result.Date)
	}
	var assigned int
	for _, update := range updates {
		if ack, ok := update.(*tg.UpdateMessageID); ok && ack.RandomID == randomID {
			assigned = ack.ID
			break
		}
	}
	for _, update := range updates {
		var value tg.MessageClass
		switch update := update.(type) {
		case *tg.UpdateNewMessage:
			value = update.Message
		case *tg.UpdateNewChannelMessage:
			value = update.Message
		}
		if message, ok := value.(*tg.Message); ok && chatID(message.PeerID) == id &&
			(assigned == message.ID || assigned == 0 && message.Out) {
			return message.ID, int64(message.Date), message.Media
		}
	}
	return assigned, date, nil
}
