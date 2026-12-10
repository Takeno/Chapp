package whatsapp

import (
	"context"
	"strings"
	"time"

	"chapp/core"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

const historyWindow = 30 * 24 * time.Hour

type inbox struct {
	ctx         context.Context
	client      *whatsmeow.Client
	contacts    store.ContactStore
	lids        store.LIDStore
	emit        func(core.Event)
	titles      map[string]string
	mutes       map[types.JID]muteObservation
	muteAliases map[types.JID]types.JID
	session     *session
}

func newInbox(ctx context.Context, client *whatsmeow.Client, lids store.LIDStore, emit func(core.Event)) *inbox {
	return &inbox{
		ctx: ctx, client: client, contacts: client.Store.Contacts, lids: lids, emit: emit,
		titles: make(map[string]string), mutes: make(map[types.JID]muteObservation),
		muteAliases: make(map[types.JID]types.JID),
	}
}

func (i *inbox) groupName(jid types.JID, title string) {
	id := jid.ToNonAD().String()
	if jid.Server != types.GroupServer || jid.User == "" || title == "" || title == i.titles[id] {
		return
	}
	i.ensureMute(jid.ToNonAD(), jid)
	i.titles[id] = title
	i.emit(core.Event{Provider: providerName, Chat: &core.Chat{ID: id, Title: title}})
}

func (i *inbox) receive(evt *events.Message, history bool, title string, historyPhone types.JID) {
	if i.ctx.Err() != nil {
		return
	}
	if isReactionMessage(evt) {
		i.reaction(evt, history, historyPhone)
		return
	}
	message, ok := normalizeMessage(evt, historyPhone, i.phoneForLID)
	if !ok {
		return
	}
	chatID, _ := types.ParseJID(message.ChatID)
	nativeChat := evt.Info.Chat
	if chatID.Server == types.DefaultUserServer && nativeChat.Server == types.DefaultUserServer {
		alternate := evt.Info.SenderAlt
		if evt.Info.IsFromMe {
			alternate = evt.Info.RecipientAlt
		}
		if alternate.Server == types.HiddenUserServer && alternate.User != "" {
			nativeChat = alternate
		}
	}
	i.ensureMute(chatID, nativeChat)
	event := core.Event{Provider: providerName, Message: &message, History: history, EditOnly: message.Edited}
	if event.EditOnly {
		i.emit(event)
		return
	}
	if history {
		event.Read = historicalOutgoingRead(message, evt.SourceWebMsg, i.phoneForLID)
		event.Reactions = i.historicalReactions(message, evt)
	}
	if quote := message.ReplyTo; quote != nil && quote.SenderID != "" {
		author := parseReplyAuthor(quote.SenderID)
		if author == i.client.Store.GetJID().ToNonAD() || author == i.client.Store.GetLID().ToNonAD() {
			quote.Sender = "Tu"
		} else {
			quote.Sender = i.contactName(author)
			if quote.Sender == "" && author == evt.Info.Sender.ToNonAD() {
				quote.Sender = evt.Info.PushName
			}
		}
	}
	if !history && !message.Outgoing {
		chat, _ := types.ParseJID(message.ChatID)
		senderID := nativeID(typingSender(chat, evt.Info.MessageSource, i.phoneForLID))
		if senderID != "" && senderID != message.SenderID {
			event.Typing = &core.Typing{ChatID: message.ChatID, SenderID: senderID}
		}
	}
	if i.titles[message.ChatID] == "" {
		if title == "" && evt.Info.Chat.Server != types.GroupServer {
			jid, _ := types.ParseJID(message.ChatID)
			title = i.contactName(jid)
			if title == "" && !evt.Info.IsFromMe {
				title = evt.Info.PushName
			}
		}
		if title != "" {
			i.titles[message.ChatID] = title
			event.Chat = &core.Chat{ID: message.ChatID, Title: title}
		}
	}
	i.emit(event)
}

func (i *inbox) contactName(jid types.JID) string {
	if i.contacts != nil {
		name, _ := i.contacts.GetContact(i.ctx, jid)
		return firstText(name.FullName, name.BusinessName, name.PushName)
	}
	return ""
}

func (i *inbox) phoneForLID(lid types.JID) types.JID {
	if i.lids == nil {
		return types.EmptyJID
	}
	phone, _ := i.lids.GetPNForLID(i.ctx, lid)
	return phone
}

func (i *inbox) rememberAlias(lid, phone types.JID) {
	if lid.Server == types.DefaultUserServer {
		lid, phone = phone, lid
	}
	if i.lids != nil && lid.Server == types.HiddenUserServer && phone.Server == types.DefaultUserServer && lid.User != "" && phone.User != "" {
		lid, phone = lid.ToNonAD(), phone.ToNonAD()
		if err := i.lids.PutLIDMapping(i.ctx, lid, phone); err == nil {
			i.reconcileMuteAlias(phone, lid)
		}
	}
}

func (i *inbox) typing(evt *events.ChatPresence) {
	if i.ctx.Err() != nil {
		return
	}
	typing, ok := normalizeTyping(evt, i.phoneForLID)
	if !ok {
		return
	}
	i.rememberAlias(evt.Sender, evt.SenderAlt)
	if typing.Active {
		jid, _ := types.ParseJID(typing.SenderID)
		name := i.contactName(jid)
		if name == "" && jid != evt.Sender.ToNonAD() {
			name = i.contactName(evt.Sender.ToNonAD())
		}
		if typing.ChatID == typing.SenderID {
			name = firstText(name, i.titles[typing.ChatID])
		}
		typing.Sender = firstText(name, typing.Sender)
	}
	i.emit(core.Event{Provider: providerName, Typing: &typing})
}

func (i *inbox) history(data *waHistorySync.HistorySync, now time.Time) {
	// The SDK may still be saving the history's phone and LID pairs when it dispatches the batch.
	var aliases []store.LIDMapping
	for _, mapping := range data.GetPhoneNumberToLidMappings() {
		lid, _ := types.ParseJID(mapping.GetLidJID())
		phone, _ := types.ParseJID(mapping.GetPnJID())
		if phone.Server == types.LegacyUserServer {
			phone.Server = types.DefaultUserServer
		}
		if lid.Server == types.HiddenUserServer && phone.Server == types.DefaultUserServer && lid.User != "" && phone.User != "" {
			aliases = append(aliases, store.LIDMapping{LID: lid.ToNonAD(), PN: phone.ToNonAD()})
		}
	}
	if len(aliases) > 0 && i.lids != nil {
		if err := i.lids.PutManyLIDMappings(i.ctx, aliases); err == nil {
			for _, alias := range aliases {
				i.reconcileMuteAlias(alias.PN, alias.LID)
			}
		}
	}
	cutoff := now.Add(-historyWindow).Unix()
	for _, conversation := range data.GetConversations() {
		jid, err := types.ParseJID(conversation.GetID())
		if err != nil || !supportedChat(jid) {
			continue
		}
		phone, _ := types.ParseJID(conversation.GetPnJID())
		if jid.Server == types.HiddenUserServer {
			i.rememberAlias(jid, phone)
		} else if jid.Server == types.DefaultUserServer {
			lid, _ := types.ParseJID(conversation.GetLidJID())
			i.rememberAlias(lid, jid)
		}
		if data.GetSyncType() != waHistorySync.HistorySync_ON_DEMAND {
			i.historyMute(jid, phone, conversation.MuteEndTime)
		}
		title := firstText(conversation.GetDisplayName(), conversation.GetName())
		var updates []*events.Message
		for _, wrapped := range conversation.GetMessages() {
			if i.ctx.Err() != nil {
				return
			}
			message := wrapped.GetMessage()
			if int64(message.GetMessageTimestamp()) < cutoff {
				continue
			}
			// Use the SDK's shared parser so live and backfilled messages have the same IDs and wrappers.
			// https://pkg.go.dev/go.mau.fi/whatsmeow#Client.ParseWebMessage
			if event, err := i.client.ParseWebMessage(jid, message); err == nil {
				if editProtocol(event) != nil || isReactionMessage(event) {
					updates = append(updates, event)
				} else {
					i.receive(event, true, title, phone)
				}
			}
		}
		// History can list edits and reactions before the original message.
		for _, update := range updates {
			i.receive(update, true, title, phone)
		}
	}
}

func supportedChat(jid types.JID) bool {
	if jid.User == "" {
		return false
	}
	switch jid.Server {
	case types.DefaultUserServer, types.HiddenUserServer, types.GroupServer:
		return true
	default:
		return false
	}
}

func normalizeMessage(evt *events.Message, historyPhone types.JID, lookupPhone func(types.JID) types.JID) (core.Message, bool) {
	if evt == nil {
		return core.Message{}, false
	}
	info := evt.Info
	if info.Timestamp.IsZero() || !supportedChat(info.Chat) || evt.IsEphemeral || evt.IsViewOnce {
		return core.Message{}, false
	}
	id, content := info.ID, evt.Message
	edit := editProtocol(evt)
	if edit != nil {
		key := edit.GetKey()
		id, content = key.GetID(), edit.GetEditedMessage()
		if remote := key.GetRemoteJID(); info.Chat.Server == types.GroupServer && remote != "" && remote != info.Chat.ToNonAD().String() {
			return core.Message{}, false
		}
	} else if evt.IsEdit || info.Edit == types.EditAttributeMessageEdit {
		return core.Message{}, false
	}
	if id == "" || content.GetExtendedTextMessage().GetViewOnce() {
		return core.Message{}, false
	}
	text := firstText(content.GetConversation(), content.GetExtendedTextMessage().GetText())
	var media *core.Media
	if item := mediaAttachment(content); item.media != nil {
		if item.viewOnce {
			return core.Message{}, false
		}
		media, text = item.metadata(evt.IsLottieSticker), item.caption
	}
	var unsupported *core.UnsupportedMessage
	quoteContext := messageQuoteContext(content)
	if text == "" && (media == nil || edit != nil) {
		if edit != nil {
			return core.Message{}, false
		}
		var nativeQuote *waE2E.ContextInfo
		unsupported, text, nativeQuote = unsupportedMessage(evt, content)
		if unsupported == nil {
			return core.Message{}, false
		}
		if nativeQuote != nil {
			quoteContext = nativeQuote
		}
	}
	chat := messageChat(info.MessageSource, historyPhone, lookupPhone)
	sender := firstText(info.PushName, info.Sender.User)
	if info.IsFromMe {
		sender = "Tu"
	}
	return core.Message{
		ID: id, ChatID: chat.String(), NativeChatID: info.Chat.String(),
		Sender: sender, SenderID: nativeID(info.Sender), Text: text,
		Time: info.Timestamp.Unix(), Outgoing: info.IsFromMe, Edited: edit != nil,
		Media: media, Unsupported: unsupported, ReplyTo: incomingQuote(quoteContext, chat, info.Chat, lookupPhone),
	}, true
}

func messageChat(source types.MessageSource, historyPhone types.JID, lookupPhone func(types.JID) types.JID) types.JID {
	phone := historyPhone
	if phone.IsEmpty() {
		phone = source.SenderAlt
		if source.IsFromMe {
			phone = source.RecipientAlt
		}
	}
	return normalizeChat(source.Chat, phone, lookupPhone)
}

func normalizeChat(jid, phone types.JID, lookupPhone func(types.JID) types.JID) types.JID {
	jid = jid.ToNonAD()
	if jid.Server == types.HiddenUserServer {
		if (phone.Server != types.DefaultUserServer || phone.User == "") && lookupPhone != nil {
			phone = lookupPhone(jid)
		}
		if phone.Server == types.DefaultUserServer && phone.User != "" {
			return phone.ToNonAD()
		}
	}
	return jid
}

func normalizeTyping(evt *events.ChatPresence, lookupPhone func(types.JID) types.JID) (core.Typing, bool) {
	if evt.IsFromMe || !supportedChat(evt.Chat) || evt.Sender.User == "" {
		return core.Typing{}, false
	}
	var active bool
	switch evt.State {
	case types.ChatPresenceComposing:
		if evt.Media != types.ChatPresenceMediaText {
			return core.Typing{}, false
		}
		active = true
	case types.ChatPresencePaused:
	default:
		return core.Typing{}, false
	}
	chat := normalizeChat(evt.Chat, evt.SenderAlt, lookupPhone)
	sender := typingSender(chat, evt.MessageSource, lookupPhone)
	return core.Typing{ChatID: chat.String(), SenderID: sender.String(), Sender: sender.User, Active: active}, true
}

func typingSender(chat types.JID, source types.MessageSource, lookupPhone func(types.JID) types.JID) types.JID {
	if chat.Server == types.GroupServer {
		return normalizeChat(source.Sender, source.SenderAlt, lookupPhone)
	}
	return chat
}

func nativeID(jid types.JID) string {
	if jid.User == "" {
		return ""
	}
	return jid.String()
}

func firstText(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
