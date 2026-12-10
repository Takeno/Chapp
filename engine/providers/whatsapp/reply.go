package whatsapp

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"chapp/core"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func buildTextMessage(text string, quote *core.Quote) *waE2E.Message {
	if quote == nil || quote.ID == "" || strings.TrimSpace(quote.Text) == "" {
		return &waE2E.Message{Conversation: proto.String(text)}
	}
	author := parseReplyAuthor(quote.SenderID)
	if author.IsEmpty() {
		return &waE2E.Message{Conversation: proto.String(text)}
	}
	return textWithContext(text, &waE2E.ContextInfo{
		StanzaID:      proto.String(quote.ID),
		Participant:   proto.String(author.String()),
		QuotedMessage: &waE2E.Message{Conversation: proto.String(quote.Text)},
	})
}

func textWithContext(text string, quote *waE2E.ContextInfo) *waE2E.Message {
	if quote == nil {
		return &waE2E.Message{Conversation: proto.String(text)}
	}
	// WhatsApp carries quotes in the extended text context.
	// https://pkg.go.dev/go.mau.fi/whatsmeow#Client.SendMessage
	return &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String(text), ContextInfo: quote}}
}

func validateReplyTarget(chatID string, replyTo *core.Message) error {
	if replyTo != nil && (replyTo.ID == "" || replyTo.ChatID != chatID) {
		return errors.New("il messaggio citato non appartiene alla conversazione WhatsApp")
	}
	return nil
}

func (s *session) quoteForReply(ctx context.Context, target *core.Message) (*waE2E.ContextInfo, error) {
	if target == nil {
		return nil, nil
	}
	quoted := quoteSnapshot(*target)
	if quoted == nil {
		return nil, errors.New("contenuto del messaggio WhatsApp citato non disponibile")
	}
	chat, err := nativeMessageChat(*target)
	if err != nil {
		return nil, err
	}
	if target.NativeChatID == "" {
		chat = s.preferredChat(ctx, chat)
	}
	var own types.JID
	if target.Outgoing && parseReplyAuthor(target.SenderID).IsEmpty() {
		own = s.client.Store.GetJID()
		useLID := chat.Server == types.HiddenUserServer
		if chat.Server == types.GroupServer {
			group, err := s.client.GetGroupInfo(ctx, chat)
			if err != nil {
				return nil, fmt.Errorf("lettura del gruppo WhatsApp per la citazione: %w", err)
			}
			useLID = group.AddressingMode == types.AddressingModeLID
		}
		if lid := s.client.Store.GetLID(); useLID && !lid.IsEmpty() {
			own = lid
		}
	}
	author := replyAuthor(*target, chat, own)
	if author.IsEmpty() {
		return nil, errors.New("mittente del messaggio WhatsApp citato non disponibile")
	}
	return &waE2E.ContextInfo{StanzaID: proto.String(target.ID), Participant: proto.String(author.String()), QuotedMessage: quoted}, nil
}

func quoteSnapshot(target core.Message) *waE2E.Message {
	if target.Media != nil {
		m := target.Media
		mimeType, caption := proto.String(m.MIME), proto.String(target.Text)
		switch m.Kind {
		case "image":
			return &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Mimetype: mimeType, Caption: caption}}
		case "sticker":
			lottie := m.MIME == stickerLottieMIME
			return &waE2E.Message{StickerMessage: &waE2E.StickerMessage{
				Mimetype: mimeType, IsAnimated: proto.Bool(m.Animated || lottie), IsLottie: proto.Bool(lottie),
			}}
		case "video":
			return &waE2E.Message{VideoMessage: &waE2E.VideoMessage{Mimetype: mimeType, Caption: caption}}
		case "audio":
			return &waE2E.Message{AudioMessage: &waE2E.AudioMessage{Mimetype: mimeType}}
		case "document":
			return &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{Mimetype: mimeType, Caption: caption, FileName: proto.String(m.Name)}}
		}
	}
	if strings.TrimSpace(target.Text) == "" {
		return nil
	}
	return &waE2E.Message{Conversation: proto.String(target.Text)}
}

func replyAuthor(target core.Message, chat, own types.JID) types.JID {
	if sender := parseReplyAuthor(target.SenderID); !sender.IsEmpty() {
		return sender
	}
	if target.Outgoing {
		return own.ToNonAD()
	}
	if isUserJID(chat) {
		return chat.ToNonAD()
	}
	return types.EmptyJID
}

func parseReplyAuthor(raw string) types.JID {
	peer, err := types.ParseJID(raw)
	if err != nil || peer.User == "" || peer.String() != raw {
		return types.EmptyJID
	}
	switch peer.Server {
	case types.DefaultUserServer, types.HiddenUserServer, types.HostedServer, types.HostedLIDServer:
		return peer.ToNonAD()
	default:
		return types.EmptyJID
	}
}

func messageQuoteContext(content *waE2E.Message) *waE2E.ContextInfo {
	if a := mediaAttachment(content); a.media != nil {
		return a.media.GetContextInfo()
	}
	return content.GetExtendedTextMessage().GetContextInfo()
}

func incomingQuote(info *waE2E.ContextInfo, chat, nativeChat types.JID, lookupPhone func(types.JID) types.JID) *core.Quote {
	if info.GetStanzaID() == "" {
		return nil
	}
	if raw := info.GetRemoteJID(); raw != "" {
		remote, err := types.ParseJID(raw)
		if err != nil || (remote.ToNonAD() != nativeChat.ToNonAD() && normalizeChat(remote, types.EmptyJID, lookupPhone) != chat) {
			return nil
		}
	}
	quote := &core.Quote{ID: info.GetStanzaID(), SenderID: nativeID(parseReplyAuthor(info.GetParticipant()))}
	quoted := (&events.Message{RawMessage: info.GetQuotedMessage()}).UnwrapRaw()
	quotedContext := messageQuoteContext(quoted.Message)
	if !quoted.IsEphemeral && !quoted.IsViewOnce && !unavailableDiagnosticContent(quoted.Message) &&
		!quoted.Message.GetExtendedTextMessage().GetViewOnce() && quotedContext.GetExpiration() == 0 {
		if a := mediaAttachment(quoted.Message); a.media != nil {
			if a.viewOnce {
				return quote
			}
			quote.Text = a.caption
			if a.kind == "sticker" {
				quote.Text = "Sticker"
				if _, animated := stickerFormat(quoted.Message.GetStickerMessage(), quoted.IsLottieSticker); animated {
					quote.Text = "Sticker animato"
				}
			}
		} else {
			quote.Text = firstText(quoted.Message.GetConversation(), quoted.Message.GetExtendedTextMessage().GetText())
		}
	}
	return quote
}
