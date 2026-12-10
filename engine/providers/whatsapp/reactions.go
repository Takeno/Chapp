package whatsapp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"chapp/core"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

func (p *Provider) SetReaction(ctx context.Context, original core.Message, emoji string) (*core.ReactionUpdate, error) {
	chat, err := validateReaction(original, emoji)
	if err != nil {
		return nil, err
	}
	session, err := p.connectedSession(ctx)
	if err != nil {
		return nil, err
	}
	ctx, cancel := session.requestContext(ctx)
	defer cancel()
	if original.NativeChatID == "" {
		chat = session.preferredChat(ctx, chat)
	}
	message := buildReaction(session.client, original, chat, emoji)
	response, err := session.client.SendMessage(ctx, chat, message)
	if err != nil {
		return nil, fmt.Errorf("reazione WhatsApp: %w", err)
	}
	return confirmedReaction(response, original, message.GetReactionMessage())
}

func validateReaction(original core.Message, emoji string) (types.JID, error) {
	if strings.TrimSpace(original.ID) == "" {
		return types.EmptyJID, errors.New("messaggio WhatsApp per la reazione non disponibile")
	}
	if emoji != strings.TrimSpace(emoji) || !utf8.ValidString(emoji) {
		return types.EmptyJID, errors.New("reazione WhatsApp non valida")
	}
	chat, err := nativeMessageChat(original)
	if err != nil {
		return types.EmptyJID, err
	}
	if !original.Outgoing && chat.Server == types.GroupServer && parseReplyAuthor(original.SenderID).IsEmpty() {
		return types.EmptyJID, errors.New("mittente del messaggio WhatsApp non disponibile")
	}
	return chat, nil
}

func buildReaction(client *whatsmeow.Client, original core.Message, chat types.JID, emoji string) *waE2E.Message {
	var sender types.JID
	if !original.Outgoing {
		sender = chat
		if chat.Server == types.GroupServer {
			sender = parseReplyAuthor(original.SenderID)
		}
	}
	return client.BuildReaction(chat, sender, original.ID, emoji)
}

func confirmedReaction(response whatsmeow.SendResponse, original core.Message, reaction *waE2E.ReactionMessage) (*core.ReactionUpdate, error) {
	if response.Timestamp.IsZero() {
		return nil, errors.New("WhatsApp non ha confermato la reazione")
	}
	// The reaction timestamp is echoed to linked devices with milliseconds intact.
	return &core.ReactionUpdate{ChatID: original.ChatID, MessageID: original.ID, Mine: true, Emoji: reaction.GetText(), TimestampMS: reaction.GetSenderTimestampMS()}, nil
}

func isReactionMessage(evt *events.Message) bool {
	return evt.Message.GetReactionMessage() != nil || evt.Message.GetEncReactionMessage() != nil
}

func (i *inbox) reaction(evt *events.Message, history bool, historyPhone types.JID) {
	info := evt.Info
	if !supportedChat(info.Chat) {
		return
	}
	reaction := evt.Message.GetReactionMessage()
	key := reaction.GetKey()
	if encrypted := evt.Message.GetEncReactionMessage(); reaction == nil && encrypted != nil {
		var err error
		reaction, err = i.client.DecryptReaction(i.ctx, evt)
		if err != nil {
			return
		}
		key = encrypted.GetTargetMessageKey()
	}
	i.rememberAlias(reactionAddress(info.Sender), reactionAddress(info.SenderAlt))
	i.rememberAlias(info.Chat, info.RecipientAlt)
	chat := messageChat(info.MessageSource, historyPhone, i.phoneForLID)
	if key.GetID() == "" || !i.reactionInChat(key.GetRemoteJID(), chat, info.Chat, info.IsFromMe) {
		return
	}
	at := reaction.GetSenderTimestampMS()
	if at <= 0 {
		at = info.Timestamp.UnixMilli()
	}
	if update, ok := i.reactionUpdate(chat, key.GetID(), info.Sender, info.SenderAlt, info.IsFromMe, reaction.GetText(), at); ok {
		i.emit(core.Event{Provider: providerName, History: history, Reactions: []core.ReactionUpdate{update}})
	}
}

func (i *inbox) historicalReactions(message core.Message, evt *events.Message) []core.ReactionUpdate {
	chat, _ := types.ParseJID(message.ChatID)
	var updates []core.ReactionUpdate
	for _, reaction := range evt.SourceWebMsg.GetReactions() {
		key := reaction.GetKey()
		if key == nil || !i.reactionInChat(key.GetRemoteJID(), chat, evt.Info.Chat, key.GetFromMe()) {
			continue
		}
		actor := parseReactionAddress(key.GetParticipant())
		at := reaction.GetSenderTimestampMS()
		if at <= 0 {
			at = message.Time * 1000
		}
		if update, ok := i.reactionUpdate(chat, message.ID, actor, types.EmptyJID, key.GetFromMe(), reaction.GetText(), at); ok {
			updates = append(updates, update)
		}
	}
	return updates
}

func (i *inbox) reactionInChat(raw string, chat, nativeChat types.JID, mine bool) bool {
	if raw == "" {
		return true
	}
	remote := parseReactionAddress(raw)
	if !supportedChat(remote) {
		return false
	}
	// Direct-chat keys can use the chat address as seen by the reacting peer.
	return remote == nativeChat.ToNonAD() || normalizeChat(remote, types.EmptyJID, i.phoneForLID) == chat ||
		(!mine && isUserJID(chat) && i.isOwnReactionAddress(remote))
}

func (i *inbox) reactionParticipant(chat, sender, alternate types.JID) (actor, alias types.JID) {
	if isUserJID(chat) {
		return chat, types.EmptyJID
	}
	sender, alternate = reactionAddress(sender), reactionAddress(alternate)
	actor = normalizeChat(sender, alternate, i.phoneForLID)
	if actor != sender {
		return actor, sender
	}
	if actor.Server == types.DefaultUserServer && actor.User != "" {
		if alternate.Server != types.HiddenUserServer || alternate.User == "" {
			alternate, _ = i.lids.GetLIDForPN(i.ctx, actor)
		}
		if alternate.Server == types.HiddenUserServer && alternate.User != "" {
			return actor, alternate.ToNonAD()
		}
	}
	return actor, types.EmptyJID
}

func parseReactionAddress(raw string) types.JID {
	jid, err := types.ParseJID(raw)
	if err != nil || jid.String() != raw {
		return types.EmptyJID
	}
	return reactionAddress(jid)
}

func reactionAddress(jid types.JID) types.JID {
	switch jid.Server {
	case types.HostedServer, types.LegacyUserServer:
		jid.Server = types.DefaultUserServer
	case types.HostedLIDServer:
		jid.Server = types.HiddenUserServer
	}
	return jid.ToNonAD()
}

func (i *inbox) isOwnReactionAddress(jid types.JID) bool {
	jid = jid.ToNonAD()
	return !jid.IsEmpty() && (jid == i.client.Store.GetJID().ToNonAD() || jid == i.client.Store.GetLID().ToNonAD())
}

func (i *inbox) reactionUpdate(chat types.JID, id string, sender, alternate types.JID, mine bool, emoji string, at int64) (core.ReactionUpdate, bool) {
	if at <= 0 || !utf8.ValidString(emoji) || emoji != strings.TrimSpace(emoji) {
		return core.ReactionUpdate{}, false
	}
	actor, alias := i.reactionParticipant(chat, sender, alternate)
	update := core.ReactionUpdate{ChatID: chat.String(), MessageID: id, Mine: mine || i.isOwnReactionAddress(actor) || i.isOwnReactionAddress(alias), Emoji: emoji, TimestampMS: at}
	if !update.Mine {
		if !isUserJID(actor) {
			return core.ReactionUpdate{}, false
		}
		update.ActorID = actor.String()
		update.ActorAlias = nativeID(alias)
	}
	return update, true
}
