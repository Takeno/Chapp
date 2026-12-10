package whatsapp

import (
	"chapp/core"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

func (i *inbox) receipt(evt *events.Receipt) {
	if i.ctx.Err() != nil {
		return
	}
	read := normalizeOutgoingRead(evt, i.phoneForLID)
	if read != nil {
		i.rememberAlias(evt.Chat, evt.SenderAlt)
		i.emit(core.Event{Provider: providerName, Read: read})
	}
}

// The SDK also emits Receipt for reads of incoming messages on our other devices.
// Group receipts identify one participant, so they cannot confirm a full group read.
// https://pkg.go.dev/go.mau.fi/whatsmeow/types/events#Receipt
func normalizeOutgoingRead(evt *events.Receipt, lookupPhone func(types.JID) types.JID) *core.OutgoingRead {
	if evt.Type != types.ReceiptTypeRead || evt.IsFromMe || evt.IsGroup || !isUserJID(evt.Chat) || evt.Timestamp.Unix() <= 0 {
		return nil
	}
	ids := make([]string, 0, len(evt.MessageIDs))
	seen := make(map[string]bool, len(evt.MessageIDs))
	for _, id := range evt.MessageIDs {
		if id != "" && !seen[id] {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	if len(ids) == 0 {
		return nil
	}
	chat := normalizeChat(evt.Chat, evt.SenderAlt, lookupPhone)
	return &core.OutgoingRead{ChatID: chat.String(), MessageIDs: ids, ReadAt: evt.Timestamp.Unix()}
}

func historicalOutgoingRead(message core.Message, web *waWeb.WebMessageInfo, lookupPhone func(types.JID) types.JID) *core.OutgoingRead {
	if !message.Outgoing || (web.GetStatus() != waWeb.WebMessageInfo_READ && len(web.GetUserReceipt()) == 0) {
		return nil
	}
	nativeChat, _ := types.ParseJID(message.NativeChatID)
	if !isUserJID(nativeChat) {
		return nil
	}
	nativeChat = nativeChat.ToNonAD()
	chat, _ := types.ParseJID(message.ChatID)
	self, _ := types.ParseJID(message.SenderID)
	if self.ToNonAD() == nativeChat || normalizeChat(self, types.EmptyJID, lookupPhone) == chat {
		return nil
	}
	var readAt int64
	if web.GetStatus() == waWeb.WebMessageInfo_READ {
		readAt = -1
	}
	// The history payload may contain both device-level delivery times and a peer read time.
	// https://pkg.go.dev/go.mau.fi/whatsmeow/proto/waWeb#UserReceipt
	for _, receipt := range web.GetUserReceipt() {
		at := receipt.GetReadTimestamp()
		if at <= 0 || at < message.Time || (readAt > 0 && at >= readAt) {
			continue
		}
		peer, err := types.ParseJID(receipt.GetUserJID())
		if err != nil || !isUserJID(peer) {
			continue
		}
		if peer.ToNonAD() == nativeChat || normalizeChat(peer, types.EmptyJID, lookupPhone) == chat {
			readAt = at
		}
	}
	if readAt == 0 {
		return nil
	}
	return &core.OutgoingRead{ChatID: message.ChatID, MessageIDs: []string{message.ID}, ReadAt: readAt}
}
