package whatsapp

import (
	"context"
	"errors"
	"fmt"
	"time"

	"chapp/core"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

func (p *Provider) SetAvailable(ctx context.Context, available bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p.online.Store(available)
	if active := p.currentSession(); active != nil {
		select {
		case active.presence <- struct{}{}:
		default:
		}
	}
	return nil
}

func (p *Provider) SetTyping(ctx context.Context, chatID string, active bool) error {
	chat, err := parseChatID(chatID)
	if err != nil {
		return err
	}
	session, err := p.connectedSession(ctx)
	if err != nil {
		return err
	}
	ctx, cancel := session.requestContext(ctx)
	defer cancel()
	state := types.ChatPresencePaused
	if active {
		state = types.ChatPresenceComposing
	}
	chat = session.preferredChat(ctx, chat)
	if err := session.client.SendChatPresence(ctx, chat, state, types.ChatPresenceMediaText); err != nil {
		return fmt.Errorf("aggiornamento digitazione WhatsApp: %w", err)
	}
	return nil
}

func (s *session) preferredChat(ctx context.Context, chat types.JID) types.JID {
	if chat.Server == types.DefaultUserServer {
		if lid, err := s.client.Store.LIDs.GetLIDForPN(ctx, chat); err == nil && lid.Server == types.HiddenUserServer && lid.User != "" {
			return lid.ToNonAD()
		}
	}
	return chat
}

func (p *Provider) MarkRead(ctx context.Context, chatID string, unread []core.Message) error {
	if len(unread) == 0 {
		return ctx.Err()
	}
	chat, err := parseChatID(chatID)
	if err != nil {
		return err
	}
	session, err := p.connectedSession(ctx)
	if err != nil {
		return err
	}
	ctx, cancel := session.requestContext(ctx)
	defer cancel()
	plan := planRead(session.preferredChat(ctx, chat), unread)
	// App-state sync updates the chat on the phone and other linked devices.
	// The individual receipts notify message senders, following SDK privacy settings.
	var failures []error
	if err := session.client.SendAppState(ctx, plan.patch); err != nil {
		failures = append(failures, fmt.Errorf("sincronizzazione lettura WhatsApp: %w", err))
	}
	readAt := time.Now()
	for _, receipt := range plan.receipts {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(failures, err)...)
		}
		if err := session.client.MarkRead(ctx, receipt.ids, readAt, receipt.chat, receipt.sender); err != nil {
			failures = append(failures, fmt.Errorf("conferma lettura WhatsApp: %w", err))
		}
	}
	return errors.Join(failures...)
}

type receiptBatch struct {
	chat   types.JID
	sender types.JID
	ids    []types.MessageID
}

type readPlan struct {
	patch    appstate.PatchInfo
	receipts []receiptBatch
}

func planRead(fallback types.JID, unread []core.Message) readPlan {
	type route struct{ chat, sender types.JID }
	byRoute := make(map[route]int)
	var plan readPlan
	for _, message := range unread {
		chat, sender := receiptRoute(fallback, message)
		if message.ID == "" || (chat.Server == types.GroupServer && sender.IsEmpty()) {
			continue
		}
		key := route{chat, sender}
		batch, ok := byRoute[key]
		if !ok {
			batch = len(plan.receipts)
			byRoute[key] = batch
			plan.receipts = append(plan.receipts, receiptBatch{chat: chat, sender: sender})
		}
		plan.receipts[batch].ids = append(plan.receipts[batch].ids, message.ID)
	}
	last := unread[len(unread)-1]
	chat, sender := receiptRoute(fallback, last)
	var key *waCommon.MessageKey
	if last.ID != "" && (chat.Server != types.GroupServer || !sender.IsEmpty()) {
		key = &waCommon.MessageKey{RemoteJID: proto.String(chat.String()), ID: proto.String(last.ID), FromMe: proto.Bool(false)}
		if !sender.IsEmpty() {
			key.Participant = proto.String(sender.String())
		}
	}
	// A legacy group row without a participant still supplies a valid timestamp range.
	plan.patch = appstate.BuildMarkChatAsRead(chat, true, time.Unix(last.Time, 0), key)
	return plan
}

func receiptRoute(fallback types.JID, message core.Message) (chat, sender types.JID) {
	chat = fallback
	if chat.Server == types.GroupServer {
		if jid, err := types.ParseJID(message.SenderID); err == nil && isUserJID(jid) {
			sender = jid.ToNonAD()
		}
	} else if jid, err := types.ParseJID(message.NativeChatID); err == nil && isUserJID(jid) {
		chat = jid.ToNonAD()
	}
	return chat, sender
}

func isUserJID(jid types.JID) bool {
	return jid.User != "" && (jid.Server == types.DefaultUserServer || jid.Server == types.HiddenUserServer)
}
