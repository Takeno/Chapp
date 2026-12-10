package telegram

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"chapp/core"
	"github.com/gotd/td/tg"
)

func (p *Provider) Edit(ctx context.Context, original core.Message, text string) error {
	if !original.Outgoing {
		return errors.New("Puoi modificare solo i tuoi messaggi Telegram")
	}
	if strings.TrimSpace(text) == "" && original.Media == nil {
		return errors.New("Inserisci il testo da salvare su Telegram")
	}
	id, err := strconv.ParseInt(original.ID, 10, 32)
	if err != nil || id < 1 || strconv.FormatInt(id, 10) != original.ID {
		return errors.New("Messaggio Telegram non valido")
	}
	conn, peer, err := p.connectedPeer(ctx, original.ChatID)
	if err != nil {
		return err
	}
	request := &tg.MessagesEditMessageRequest{Peer: peer, ID: int(id)}
	request.SetMessage(text)
	result, err := conn.client.API().MessagesEditMessage(ctx, request)
	if tg.IsMessageNotModified(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("Modifica su Telegram: %w", err)
	}
	// Consume the returned pts without retrying an edit that the server accepted.
	_ = conn.client.Updates().Handle(ctx, result)
	return nil
}
