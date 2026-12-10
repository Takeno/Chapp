package whatsapp

import (
	"context"
	"errors"
	"time"

	"chapp/core"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

var _ core.StickerRecoveryProvider = (*Provider)(nil)

type stickerRequest struct {
	requestID, messageID string
	chat, native         types.JID
	done                 chan error
}

func (r *stickerRequest) matches(evt *events.Message) bool {
	peer := func(j types.JID) bool { return j.ToNonAD() == r.chat || j.ToNonAD() == r.native }
	return evt.UnavailableRequestID == r.requestID && evt.Info.ID == r.messageID &&
		!evt.Info.IsFromMe && peer(evt.Info.Chat) && peer(evt.Info.Sender) &&
		evt.SourceWebMsg.GetMessageTimestamp() > 0 && !evt.IsViewOnce && !evt.IsEphemeral &&
		evt.Message.GetStickerMessage() != nil
}

func (p *Provider) RecoverSticker(ctx context.Context, chatID, messageID string) error {
	chat, err := parseChatID(chatID)
	if err != nil || chat.Server == types.GroupServer || messageID == "" {
		return errors.New("Recupero disponibile solo per sticker ricevuti in chat diretta")
	}
	s, err := p.connectedSession(ctx)
	if err != nil {
		return err
	}
	ctx, cancel := s.requestContext(ctx)
	defer cancel()
	client := s.client
	native := s.preferredChat(ctx, chat)
	// Only request an incoming key already observed by this linked device.
	// The SDK resolves both phone and LID aliases for the lookup.
	_, sender, err := client.Store.MsgSecrets.GetMessageSecret(ctx, native, native, messageID)
	if err != nil || sender.IsEmpty() || (sender != native && sender != chat) {
		return errors.New("Messaggio ricevuto non trovato nella sessione WhatsApp")
	}
	own := client.Store.GetJID().ToNonAD()
	if own.IsEmpty() || sender == own || sender == client.Store.GetLID().ToNonAD() {
		return errors.New("Mittente WhatsApp non valido")
	}
	r := &stickerRequest{requestID: client.GenerateMessageID(), messageID: messageID,
		chat: chat, native: native, done: make(chan error, 1)}
	if !s.recovering.TryLock() {
		return errors.New("Recupero WhatsApp già in corso")
	}
	defer s.recovering.Unlock()
	s.recovery.Store(r)
	// Same destination and peer flag as SendPeerMessage, with a preallocated
	// ID so a reply arriving before the server acknowledgement is correlated.
	payload := client.BuildUnavailableMessageRequest(sender, sender, messageID)
	_, err = client.SendMessage(ctx, own, payload, whatsmeow.SendRequestExtra{Peer: true, ID: r.requestID})
	if err != nil {
		s.recovery.CompareAndSwap(r, nil)
		return errors.New("Richiesta al telefono non riuscita")
	}
	select {
	case err := <-r.done:
		return err
	case <-ctx.Done():
		s.recovery.CompareAndSwap(r, nil)
		return ctx.Err()
	case <-time.After(30 * time.Second):
		// A sleeping primary may answer after the IPC client stops waiting.
		// Retain just this key until expiry or the next explicit request.
		time.AfterFunc(10*time.Minute, func() { s.recovery.CompareAndSwap(r, nil) })
		return errors.New("Risposta in attesa. Apri WhatsApp sul telefono entro 10 minuti per completare il recupero")
	}
}

func (s *session) handleRecovery(evt *events.Message, messages *inbox) bool {
	r := s.recovery.Load()
	if r != nil && evt.UnavailableRequestID == r.requestID {
		if r.matches(evt) && s.recovery.CompareAndSwap(r, nil) {
			messages.receive(evt, true, "", r.chat)
			r.done <- nil
		}
		return true
	}
	// The SDK dispatches recovered messages before their protocol envelope.
	// An empty response means the primary has no matching copy.
	if r != nil && evt.Info.IsFromMe && evt.Info.Sender.Device == 0 {
		response := evt.Message.GetProtocolMessage().GetPeerDataOperationRequestResponseMessage()
		if response.GetStanzaID() == r.requestID && s.recovery.CompareAndSwap(r, nil) {
			r.done <- errors.New("Il telefono non ha restituito lo sticker richiesto")
			return true
		}
	}
	// Never count an unsolicited or late reply as a new incoming message.
	return evt.UnavailableRequestID != "" && !s.client.AutomaticMessageRerequestFromPhone
}
