package whatsapp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"chapp/core"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// WhatsApp's published edit window. https://faq.whatsapp.com/6614640168569481/
const editWindow = 15 * time.Minute

func (p *Provider) Edit(ctx context.Context, original core.Message, text string) error {
	chat, err := validateEdit(original, text, time.Now())
	if err != nil {
		return err
	}
	session, err := p.connectedSession(ctx)
	if err != nil {
		return err
	}
	ctx, cancel := session.requestContext(ctx)
	defer cancel()
	if original.NativeChatID == "" {
		chat = session.preferredChat(ctx, chat)
	}

	// BuildEdit references the original ID. SendMessage generates a separate ID for the edit envelope.
	// https://pkg.go.dev/go.mau.fi/whatsmeow#Client.BuildEdit
	edit := session.client.BuildEdit(chat, original.ID, buildTextMessage(text, original.ReplyTo))
	response, err := session.client.SendMessage(ctx, chat, edit)
	if err != nil {
		return fmt.Errorf("modifica WhatsApp: %w", err)
	}
	if response.Timestamp.IsZero() {
		return errors.New("WhatsApp non ha confermato la modifica")
	}
	return nil
}

func validateEdit(original core.Message, text string, now time.Time) (types.JID, error) {
	if original.Media != nil {
		return types.EmptyJID, errors.New("puoi modificare solo i messaggi WhatsApp di testo")
	}
	if !original.Outgoing || original.ID == "" {
		return types.EmptyJID, errors.New("puoi modificare solo i tuoi messaggi WhatsApp inviati")
	}
	if strings.TrimSpace(text) == "" || !utf8.ValidString(text) {
		return types.EmptyJID, errors.New("inserisci un testo valido per il messaggio WhatsApp")
	}
	if original.Time <= 0 || !now.Before(time.Unix(original.Time, 0).Add(editWindow)) {
		return types.EmptyJID, errors.New("WhatsApp permette la modifica entro 15 minuti dall’invio")
	}
	return nativeMessageChat(original)
}

func nativeMessageChat(message core.Message) (types.JID, error) {
	chat, err := parseChatID(message.ChatID)
	if err != nil || message.NativeChatID == "" {
		return chat, err
	}
	native, err := types.ParseJID(message.NativeChatID)
	if err != nil || native.String() != message.NativeChatID || !supportedChat(native) {
		return types.EmptyJID, errors.New("conversazione nativa del messaggio WhatsApp non valida")
	}
	native = native.ToNonAD()
	if native != chat && (native.Server == chat.Server || !isUserJID(native) || !isUserJID(chat)) {
		return types.EmptyJID, errors.New("la conversazione nativa del messaggio WhatsApp non corrisponde")
	}
	return native, nil
}

func editProtocol(evt *events.Message) *waE2E.ProtocolMessage {
	if protocol := evt.Message.GetProtocolMessage(); protocol.GetType() == waE2E.ProtocolMessage_MESSAGE_EDIT {
		return protocol
	}
	// ParseWebMessage exposes the new text directly after resolving the original ID.
	// Read the envelope in that path to distinguish an edit from a new message.
	if evt.SourceWebMsg != nil && evt.RawMessage != evt.Message {
		if protocol := events.UnwrapMessage(evt.RawMessage).GetProtocolMessage(); protocol.GetType() == waE2E.ProtocolMessage_MESSAGE_EDIT {
			return protocol
		}
	}
	return nil
}
