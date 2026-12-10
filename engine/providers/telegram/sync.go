package telegram

import (
	"context"
	"errors"
	"time"

	"chapp/core"
	"github.com/gotd/td/tg"
)

const recentHistoryLimit = 30

type recentDialog struct {
	peer          tg.PeerClass
	readOutboxMax int
}

func (c *connection) syncRecent(ctx context.Context) error {
	c.syncMuteDefaults(ctx)
	dialogs, err := c.recentDialogs(ctx, 0, 40)
	archived, archiveErr := c.recentDialogs(ctx, 1, 20)
	c.queueMuteRefresh()
	syncErr := errors.Join(err, archiveErr)
	for _, dialog := range append(dialogs, archived...) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := c.loadHistory(ctx, dialog); err != nil && syncErr == nil {
			syncErr = err
		}
	}
	return syncErr
}

func (c *connection) recentDialogs(ctx context.Context, folder, limit int) ([]recentDialog, error) {
	request := &tg.MessagesGetDialogsRequest{OffsetPeer: &tg.InputPeerEmpty{}, Limit: limit}
	request.SetFolderID(folder)
	asOf := time.Now()
	muteAsOf := c.mutes.snapshot()
	result, err := c.client.API().MessagesGetDialogs(ctx, request)
	if err != nil {
		return nil, err
	}
	page, ok := result.AsModified()
	if !ok {
		return nil, nil
	}
	users, chats := page.GetUsers(), page.GetChats()
	if err := c.client.Peers().Apply(ctx, users, chats); err != nil {
		return nil, err
	}
	entities := tg.EntitiesFrom(users, chats)
	var dialogs []recentDialog
	var storageErr error
	for _, value := range page.GetDialogs() {
		dialog, ok := value.(*tg.Dialog)
		if !ok {
			continue
		}
		id := chatID(dialog.Peer)
		if id == "" {
			continue
		}
		if err := c.persistAccessHash(ctx, entities, dialog.Peer); err != nil && storageErr == nil {
			storageErr = err
		}
		c.observeDialogMute(ctx, entities, dialog, muteAsOf)
		if title := c.title(ctx, entities, dialog.Peer); title != "" {
			c.publish(core.Event{Chat: &core.Chat{ID: id, Title: title}})
		}
		dialogs = append(dialogs, recentDialog{peer: dialog.Peer, readOutboxMax: dialog.ReadOutboxMaxID})
	}
	for _, value := range page.GetMessages() {
		if event := c.historyMessageEvent(ctx, entities, value, asOf); event.Message != nil {
			c.publish(event)
		}
	}
	return dialogs, storageErr
}

func (c *connection) persistAccessHash(ctx context.Context, entities tg.Entities, peer tg.PeerClass) error {
	self := c.client.ID()
	switch peer := peer.(type) {
	case *tg.PeerUser:
		user := entities.Users[peer.UserID]
		if user != nil && !user.Min && user.AccessHash != 0 {
			return c.storage.SetUserAccessHash(ctx, self, peer.UserID, user.AccessHash)
		}
	case *tg.PeerChannel:
		channel := entities.Channels[peer.ChannelID]
		if channel != nil && !channel.Min && channel.AccessHash != 0 {
			return c.storage.SetChannelAccessHash(ctx, self, peer.ChannelID, channel.AccessHash)
		}
	}
	return nil
}

func (c *connection) loadHistory(ctx context.Context, dialog recentDialog) error {
	peer, err := c.inputPeer(ctx, dialog.peer)
	if err != nil {
		return err
	}
	asOf := time.Now()
	result, err := c.client.API().MessagesGetHistory(ctx, &tg.MessagesGetHistoryRequest{
		Peer: peer, Limit: recentHistoryLimit,
	})
	if err != nil {
		return err
	}
	page, ok := result.AsModified()
	if !ok {
		return nil
	}
	users, chats := page.GetUsers(), page.GetChats()
	if err := c.client.Peers().Apply(ctx, users, chats); err != nil {
		return err
	}
	entities := tg.EntitiesFrom(users, chats)
	id := chatID(dialog.peer)
	var lastRead int
	for _, value := range page.GetMessages() {
		event := c.historyMessageEvent(ctx, entities, value, asOf)
		message := event.Message
		if message == nil {
			continue
		}
		c.publish(event)
		if message.Outgoing && message.Sequence > lastRead && message.Sequence <= dialog.readOutboxMax && message.ChatID == id {
			lastRead = message.Sequence
		}
	}
	c.queueOutboxRead(dialog.peer, lastRead, true)
	return nil
}

func (c *connection) historyMessageEvent(ctx context.Context, entities tg.Entities, value tg.MessageClass, asOf time.Time) core.Event {
	event := c.messageEvent(ctx, entities, value, core.Event{History: true})
	for i := range event.Reactions {
		event.Reactions[i].AsOf = asOf
	}
	return event
}
