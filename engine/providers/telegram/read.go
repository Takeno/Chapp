package telegram

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"chapp/core"
	"github.com/gotd/td/tg"
)

func (p *Provider) MarkRead(ctx context.Context, chatID string, unread []core.Message) error {
	if len(unread) == 0 {
		return ctx.Err()
	}
	var maxID int
	for _, message := range unread {
		if message.Outgoing || (message.ChatID != "" && message.ChatID != chatID) {
			continue
		}
		id, err := strconv.ParseInt(message.ID, 10, 32)
		if err == nil && id > int64(maxID) && strconv.FormatInt(id, 10) == message.ID {
			maxID = int(id)
		}
	}
	if maxID == 0 {
		return errors.New("Nessun messaggio Telegram valido per confermare la lettura")
	}
	conn, peer, err := p.connectedPeer(ctx, chatID)
	if err != nil {
		return err
	}
	api := conn.client.API()
	if channel, ok := peer.(*tg.InputPeerChannel); ok {
		confirmed, err := api.ChannelsReadHistory(ctx, &tg.ChannelsReadHistoryRequest{
			Channel: &tg.InputChannel{ChannelID: channel.ChannelID, AccessHash: channel.AccessHash},
			MaxID:   maxID,
		})
		if err != nil {
			return fmt.Errorf("Lettura del canale Telegram: %w", err)
		}
		if !confirmed {
			return errors.New("Telegram non ha confermato la lettura del canale")
		}
		return nil
	}
	result, err := api.MessagesReadHistory(ctx, &tg.MessagesReadHistoryRequest{Peer: peer, MaxID: maxID})
	if err != nil {
		return fmt.Errorf("Lettura della conversazione Telegram: %w", err)
	}
	// This read has succeeded on Telegram. Feed its common pts to the updates
	// manager without retrying the read if the manager is shutting down.
	_ = conn.client.Updates().HandleAffected(ctx, 0, result.Pts, result.PtsCount)
	return nil
}
