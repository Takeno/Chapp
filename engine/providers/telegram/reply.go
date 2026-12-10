package telegram

import (
	"errors"
	"strconv"

	"chapp/core"
	"github.com/gotd/td/tg"
)

func replyTarget(chat string, message *core.Message) (*tg.InputReplyToMessage, error) {
	if message == nil {
		return nil, nil
	}
	if message.ChatID != "" && message.ChatID != chat {
		return nil, errors.New("Puoi rispondere solo a un messaggio della stessa conversazione Telegram")
	}
	id, err := strconv.ParseInt(message.ID, 10, 32)
	if err != nil || id < 1 || strconv.FormatInt(id, 10) != message.ID {
		return nil, errors.New("Messaggio Telegram di risposta non valido")
	}
	return &tg.InputReplyToMessage{ReplyToMsgID: int(id)}, nil
}

func replyQuote(message *tg.Message, chat string) *core.Quote {
	header, ok := message.ReplyTo.(*tg.MessageReplyHeader)
	if !ok || header == nil || header.ReplyToScheduled || header.ReplyToEphemeral || header.ReplyToMsgID < 1 || header.ReplyToMsgID == message.ID {
		return nil
	}
	if header.ReplyToPeerID != nil {
		if chatID(header.ReplyToPeerID) != chat {
			return nil
		}
	} else if _, foreign := header.GetReplyFrom(); foreign {
		return nil
	}
	// Non-General forum posts also use the reply field to identify their topic.
	// A distinct target or an explicit quote indicates an actual reply.
	if header.ForumTopic && !header.Quote && header.QuoteText == "" &&
		(header.ReplyToTopID == 0 || header.ReplyToTopID == header.ReplyToMsgID) {
		return nil
	}
	return &core.Quote{ID: strconv.Itoa(header.ReplyToMsgID), Text: header.QuoteText}
}
