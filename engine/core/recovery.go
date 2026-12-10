package core

import (
	"context"
	"errors"
	"strings"
)

// StickerRecoveryProvider imports an explicitly requested missing sticker as
// history. A transport acknowledgement alone does not complete the operation.
type StickerRecoveryProvider interface {
	RecoverSticker(ctx context.Context, chatID, messageID string) error
}

func (e *Engine) recoverSticker(ctx context.Context, p Provider, req Request) error {
	source, ok := p.(StickerRecoveryProvider)
	if !ok || !e.ready(req.Provider) || strings.TrimSpace(req.MessageID) == "" {
		return errors.New("Recupero sticker non disponibile")
	}
	var needsRecovery bool
	if err := e.store.db.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT 1 FROM messages
		WHERE provider=? AND chat=? AND id=? AND (unsupported_kind='' OR outgoing=1))`,
		req.Provider, req.ChatID, req.MessageID).Scan(&needsRecovery); err != nil {
		return err
	}
	if needsRecovery {
		if err := source.RecoverSticker(ctx, req.ChatID, req.MessageID); err != nil {
			return err
		}
	}
	msg, err := e.store.message(req.Provider, req.ChatID, req.MessageID)
	if err != nil || msg.Outgoing || msg.Media == nil || msg.Media.Kind != "sticker" || len(msg.Media.Ref) == 0 {
		return errors.New("Sticker non disponibile nella cronologia")
	}
	return nil
}
