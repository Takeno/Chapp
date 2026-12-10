package core

import (
	"context"
	"errors"
	"fmt"
	"unicode/utf8"
)

func (e *Engine) edit(ctx context.Context, p Provider, req Request) (any, error) {
	original, err := e.store.message(req.Provider, req.ChatID, req.MessageID)
	if err != nil {
		return nil, err
	}
	if original.Unsupported != nil {
		return nil, errors.New("La modifica dei messaggi non supportati non è disponibile")
	}
	if original.Media != nil {
		return nil, errors.New("La modifica degli allegati non è disponibile")
	}
	if !original.Outgoing {
		return nil, errors.New("Puoi modificare solo i tuoi messaggi")
	}
	if original.Text == req.Text {
		return struct{}{}, nil
	}
	if err = p.Edit(ctx, original, req.Text); err != nil {
		return nil, err
	}
	original.Text, original.Edited = req.Text, true
	if err = e.store.Apply(Event{Provider: req.Provider, Message: &original, EditOnly: true}); err != nil {
		return nil, fmt.Errorf("Modifica confermata, aggiornamento locale fallito: %w", err)
	}
	e.notify()
	return struct{}{}, nil
}

// StickerSender can resend a native sticker already present in the same chat.
// The IPC caller supplies a message ID only, never a native sticker reference.
type StickerSender interface {
	SendSticker(context.Context, Message) (Message, error)
}

func (e *Engine) send(ctx context.Context, p Provider, req Request) (any, error) {
	var replyTo *Message
	if req.ReplyToID != "" && req.Method != "sendSticker" {
		target, err := e.store.message(req.Provider, req.ChatID, req.ReplyToID)
		if err != nil {
			return nil, err
		}
		target.Text = target.preview(req.Provider)
		replyTo = &target
	}
	var msg Message
	var err error
	var data []byte
	switch req.Method {
	case "sendSticker":
		sender, ok := p.(StickerSender)
		if !ok || req.MessageID == "" || req.Text != "" || req.ReplyToID != "" || req.UploadID != "" {
			return nil, errors.New("Invio dello sticker non disponibile")
		}
		if !e.ready(req.Provider) {
			return nil, errors.New("L’account deve essere collegato prima di inviare")
		}
		original, errLookup := e.store.message(req.Provider, req.ChatID, req.MessageID)
		if errLookup != nil {
			return nil, errLookup
		}
		if original.Media == nil || original.Media.Kind != "sticker" {
			return nil, errors.New("Il messaggio non contiene uno sticker")
		}
		msg, err = sender.SendSticker(ctx, original)
	case "sendMedia":
		data, err = e.store.takeUpload(req.UploadID)
		if err != nil {
			return nil, err
		}
		if !e.ready(req.Provider) {
			return nil, errors.New("L’account deve essere collegato prima di inviare")
		}
		if utf8.RuneCountInString(req.Text) > 1024 {
			return nil, errors.New("La didascalia può contenere fino a 1024 caratteri")
		}
		media := identifyMedia(req.FileName, data)
		msg, err = p.(MediaProvider).SendMedia(ctx, req.ChatID, req.Text, media, data, replyTo)
		if msg.Media == nil {
			msg.Media = &media
		}
	default:
		msg, err = p.Send(ctx, req.ChatID, req.Text, replyTo)
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return nil, errors.New("Consegna incerta. Controlla la conversazione prima di inviare di nuovo.")
	}
	if err != nil {
		return nil, err
	}
	if len(data) > 0 {
		// Delivery already succeeded. On a cache write failure, keep the message
		// and allow the UI to fetch the original from the service.
		_ = cacheMedia(e.store.mediaPath(req.Provider, msg), data)
	}
	if replyTo != nil {
		msg.ReplyTo = &Quote{ID: replyTo.ID, Sender: replyTo.Sender, Text: replyTo.Text}
	}
	if err = e.store.Apply(Event{Provider: req.Provider, Message: &msg}); err != nil {
		return nil, fmt.Errorf("Messaggio inviato, salvataggio locale fallito: %w", err)
	}
	e.notify()
	return struct{}{}, nil
}
