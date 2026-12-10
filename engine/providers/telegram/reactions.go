package telegram

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"chapp/core"
	"github.com/gotd/td/tg"
)

const maxReactionRefreshIDs = 100

var _ core.ReactionRefresher = (*Provider)(nil)

func registerReactions(dispatcher tg.UpdateDispatcher, publish func(core.Event)) {
	dispatcher.OnMessageReactions(func(_ context.Context, _ tg.Entities, update *tg.UpdateMessageReactions) error {
		if chat := chatID(update.Peer); chat != "" && update.MsgID > 0 {
			publish(core.Event{Reactions: []core.ReactionUpdate{reactionSummary(chat, update.MsgID, update.Reactions)}})
		}
		return nil
	})
}

func reactionSummary(chat string, id int, native tg.MessageReactions) core.ReactionUpdate {
	summary := make([]core.Reaction, 0, len(native.Results))
	for _, count := range native.Results {
		reaction, ok := count.Reaction.(*tg.ReactionEmoji)
		if !ok || reaction == nil || reaction.Emoticon == "" || count.Count <= 0 {
			continue
		}
		emoji := reaction.Emoticon
		if emoji == "❤" {
			emoji = "❤️"
		}
		_, chosen := count.GetChosenOrder()
		summary = append(summary, core.Reaction{Emoji: emoji, Count: count.Count, Mine: chosen && !native.Min})
	}
	return core.ReactionUpdate{ChatID: chat, MessageID: strconv.Itoa(id), Summary: summary, KeepMine: native.Min}
}

func reactionMessageID(value string) (int, error) {
	id, err := strconv.ParseInt(value, 10, 32)
	if err != nil || id < 1 || strconv.FormatInt(id, 10) != value {
		return 0, errors.New("Messaggio Telegram non valido")
	}
	return int(id), nil
}

func (p *Provider) SetReaction(ctx context.Context, original core.Message, emoji string) (*core.ReactionUpdate, error) {
	id, err := reactionMessageID(original.ID)
	if err != nil {
		return nil, err
	}
	conn, peer, err := p.connectedPeer(ctx, original.ChatID)
	if err != nil {
		return nil, err
	}
	api := conn.client.API()
	// Sending replaces the selected vector. Check the native selection first
	// so existing custom emoji remain selected. Paid reactions are separate.
	current, err := api.MessagesGetMessagesReactions(ctx, &tg.MessagesGetMessagesReactionsRequest{Peer: peer, ID: []int{id}})
	if err != nil {
		return nil, fmt.Errorf("Lettura delle reazioni Telegram: %w", err)
	}
	native := nativeReactionSnapshots(current, original.ChatID)[id]
	if native == nil {
		if _, complete := current.(*tg.Updates); !complete {
			return nil, errors.New("Telegram non ha restituito le reazioni del messaggio")
		}
		native = &tg.MessageReactions{}
	}
	chosen, err := replaceStandardReaction(native, emoji)
	if err != nil {
		return nil, err
	}
	request := &tg.MessagesSendReactionRequest{Peer: peer, MsgID: id}
	if len(chosen) > 0 {
		request.SetReaction(chosen)
	}
	result, err := api.MessagesSendReaction(ctx, request)
	if tg.IsMessageNotModified(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("Reazione su Telegram: %w", err)
	}
	native = nativeReactionSnapshots(result, original.ChatID)[id]
	var update *core.ReactionUpdate
	if native != nil {
		// The accepted selection supplies the chosen flags missing from a min
		// acknowledgement. Set them before dispatch so both paths agree.
		completeReactionAcknowledgement(native, telegramEmoticon(emoji))
		summary := reactionSummary(original.ChatID, id, *native)
		update = &summary
	}
	// Keep pts in sync when the reaction acknowledgement includes a message edit.
	_ = conn.client.Updates().Handle(ctx, result)
	return update, nil
}

func completeReactionAcknowledgement(native *tg.MessageReactions, emoticon string) {
	if !native.Min {
		return
	}
	native.Min = false
	native.Flags.Unset(0)
	for i, count := range native.Results {
		if reaction, ok := count.Reaction.(*tg.ReactionEmoji); ok && reaction != nil {
			count = tg.ReactionCount{Reaction: reaction, Count: count.Count}
			if emoticon != "" && telegramEmoticon(reaction.Emoticon) == emoticon {
				count.SetChosenOrder(0)
			}
			native.Results[i] = count
		}
	}
}

func replaceStandardReaction(native *tg.MessageReactions, emoji string) ([]tg.ReactionClass, error) {
	var custom []tg.ReactionCount
	for _, count := range native.Results {
		if _, ok := count.Reaction.(*tg.ReactionCustomEmoji); !ok {
			continue
		}
		if native.Min {
			return nil, errors.New("Telegram non ha confermato quali reazioni personalizzate mantenere")
		}
		if _, chosen := count.GetChosenOrder(); chosen {
			custom = append(custom, count)
		}
	}
	slices.SortStableFunc(custom, func(a, b tg.ReactionCount) int { return cmp.Compare(a.ChosenOrder, b.ChosenOrder) })
	chosen := make([]tg.ReactionClass, 0, len(custom)+1)
	for _, count := range custom {
		chosen = append(chosen, count.Reaction)
	}
	if emoji != "" {
		chosen = append(chosen, &tg.ReactionEmoji{Emoticon: telegramEmoticon(emoji)})
	}
	return chosen, nil
}

func telegramEmoticon(emoji string) string {
	return strings.ReplaceAll(emoji, "\uFE0F", "")
}

func (p *Provider) RefreshReactions(ctx context.Context, chat string, messageIDs []string) error {
	if len(messageIDs) == 0 {
		return ctx.Err()
	}
	if len(messageIDs) > maxReactionRefreshIDs {
		return errors.New("Troppi messaggi Telegram per aggiornare le reazioni")
	}
	ids := make([]int, 0, len(messageIDs))
	for _, value := range messageIDs {
		id, err := reactionMessageID(value)
		if err != nil {
			return err
		}
		ids = append(ids, id)
	}
	conn, peer, err := p.connectedPeer(ctx, chat)
	if err != nil {
		return err
	}
	asOf := time.Now()
	result, err := conn.client.API().MessagesGetMessagesReactions(ctx, &tg.MessagesGetMessagesReactionsRequest{Peer: peer, ID: ids})
	if err != nil {
		return fmt.Errorf("Aggiornamento delle reazioni Telegram: %w", err)
	}
	// These are read-only snapshots, published with the request timestamp so
	// the store can keep any newer updates received while the RPC was in flight.
	if event := reactionSnapshotEvent(result, chat, ids, asOf); len(event.Reactions) != 0 {
		conn.publish(event)
	}
	return nil
}

func reactionSnapshotEvent(result tg.UpdatesClass, chat string, ids []int, asOf time.Time) core.Event {
	native := nativeReactionSnapshots(result, chat)
	// Telegram omits messages with no reactions in a complete batch response.
	_, complete := result.(*tg.Updates)
	var event core.Event
	for _, id := range ids {
		reactions := native[id]
		if reactions == nil {
			if !complete {
				continue
			}
			reactions = &tg.MessageReactions{}
		}
		update := reactionSummary(chat, id, *reactions)
		update.AsOf = asOf
		event.Reactions = append(event.Reactions, update)
	}
	return event
}

func nativeReactionSnapshots(result tg.UpdatesClass, chat string) map[int]*tg.MessageReactions {
	var updates []tg.UpdateClass
	switch result := result.(type) {
	case *tg.Updates:
		updates = result.Updates
	case *tg.UpdatesCombined:
		updates = result.Updates
	case *tg.UpdateShort:
		updates = []tg.UpdateClass{result.Update}
	}
	snapshots := make(map[int]*tg.MessageReactions)
	for _, update := range updates {
		var message tg.MessageClass
		switch update := update.(type) {
		case *tg.UpdateMessageReactions:
			if chatID(update.Peer) == chat {
				snapshots[update.MsgID] = &update.Reactions
			}
		case *tg.UpdateEditMessage:
			message = update.Message
		case *tg.UpdateEditChannelMessage:
			message = update.Message
		}
		if native, ok := message.(*tg.Message); ok && chatID(native.PeerID) == chat {
			if _, present := native.GetReactions(); present {
				snapshots[native.ID] = &native.Reactions
			}
		}
	}
	return snapshots
}
