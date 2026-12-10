package whatsapp

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"chapp/core"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

type muteObservation struct {
	native        types.JID
	checkedNative types.JID
	until         int64
	actionAt      time.Time
	fromStore     bool
}

func (p *Provider) SetCachedChats(chatIDs []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cachedChats = append([]string(nil), chatIDs...)
}

func (p *Provider) SetMute(ctx context.Context, chatID string, until int64) error {
	chat, err := parseChatID(chatID)
	if err != nil {
		return err
	}
	if until < -1 || until > math.MaxInt64/1000 {
		return errors.New("scadenza del silenziamento WhatsApp non valida")
	}
	active, err := p.connectedSession(ctx)
	if err != nil {
		return err
	}
	ctx, cancel := active.requestContext(ctx)
	defer cancel()
	// The collection version is shared by every WhatsApp chat.
	select {
	case active.muteWrites <- struct{}{}:
		defer func() { <-active.muteWrites }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	key := chat
	if chat.Server == types.HiddenUserServer {
		if phone, err := active.client.Store.LIDs.GetPNForLID(ctx, chat); err == nil && phone.Server == types.DefaultUserServer && phone.User != "" {
			key = phone.ToNonAD()
		}
	}
	native := chat
	if observed, ok := active.muteTargets.Load(key); ok {
		native = observed.(types.JID)
	} else {
		native = active.preferredChat(ctx, chat)
	}
	if err := active.client.SendAppState(ctx, buildMutePatch(native, until)); err != nil {
		return fmt.Errorf("aggiornamento silenziamento WhatsApp: %w", err)
	}
	return nil
}

func buildMutePatch(chat types.JID, until int64) appstate.PatchInfo {
	var end *int64
	if until > 0 {
		end = new(until * 1000)
	}
	return appstate.BuildMuteAbs(chat, until != 0, end)
}

func (i *inbox) loadMutes(chatIDs []string) {
	for _, chatID := range chatIDs {
		if i.ctx.Err() != nil {
			return
		}
		native, err := parseChatID(chatID)
		if err != nil {
			continue
		}
		chat := normalizeChat(native, types.EmptyJID, i.phoneForLID)
		if chat != native {
			i.muteAliases[chat] = native
			if cached := i.mutes[chat]; !cached.native.IsEmpty() {
				i.publishMuteForID(native, cached)
				continue
			}
		}
		i.ensureMute(chat, native)
	}
}

// ensureMute runs before publishing a chat or message. Look up persisted
// settings once per chat and reconcile a LID observed before its phone alias.
func (i *inbox) ensureMute(chat, native types.JID) {
	chat = normalizeChat(chat, types.EmptyJID, i.phoneForLID)
	native = native.ToNonAD()
	if native != chat {
		i.reconcileMuteAlias(chat, native)
	}
	current := i.mutes[chat]
	if !current.actionAt.IsZero() || (!current.checkedNative.IsEmpty() &&
		(native == chat || native == current.checkedNative)) {
		return
	}
	settings := i.client.Store.ChatSettings
	if settings == nil {
		return
	}
	// The modern direct-chat address is the LID. A legacy PN may be the
	// sole stored address on an existing linked device.
	if native == chat && chat.Server == types.DefaultUserServer && i.lids != nil {
		if lid, err := i.lids.GetLIDForPN(i.ctx, chat); err == nil && isUserJID(lid) {
			native = lid.ToNonAD()
		}
	}
	var observed muteObservation
	for _, candidate := range []types.JID{native, chat} {
		stored, err := settings.GetChatSettings(i.ctx, candidate)
		if err != nil {
			return
		}
		if stored.Found {
			until := muteUntilSeconds(stored.MutedUntil)
			// A zero on an alias can be the default in a row created by
			// an unrelated setting such as pinning.
			if observed.native.IsEmpty() || until != 0 {
				observed = muteObservation{native: candidate, until: until, fromStore: true}
			}
		}
		if candidate == chat || observed.until != 0 {
			break
		}
	}
	current.checkedNative = native
	i.mutes[chat] = current
	if !observed.native.IsEmpty() {
		i.publishMute(chat, observed)
	}
}

func (i *inbox) reconcileMuteAlias(chat, lid types.JID) {
	prior, ok := i.mutes[lid]
	if !ok || lid == chat {
		return
	}
	delete(i.mutes, lid)
	i.muteAliases[chat] = lid
	current := i.mutes[chat]
	winner := current
	if prior.actionAt.After(current.actionAt) || current.native.IsEmpty() ||
		(prior.fromStore && !current.fromStore && current.actionAt.IsZero()) {
		winner = prior
	}
	if !winner.actionAt.IsZero() {
		i.syncMuteSettings(chat, lid, winner.until)
	}
	if winner != current && !winner.native.IsEmpty() {
		i.publishMute(chat, winner)
	} else if !winner.native.IsEmpty() {
		i.publishMuteForID(lid, winner)
	}
}

func (i *inbox) historyMute(chat, phone types.JID, end *uint64) {
	chatID := normalizeChat(chat, phone, i.phoneForLID)
	i.ensureMute(chatID, chat)
	if end == nil || !i.mutes[chatID].native.IsEmpty() {
		return
	}
	until := int64(*end)
	switch {
	case until < 0:
		until = -1
	case until >= 1_000_000_000_000:
		until /= 1000
	}
	i.publishMute(chatID, muteObservation{native: chat, until: until})
}

func (i *inbox) applyMute(event *events.Mute) {
	if !supportedChat(event.JID) || event.Action == nil || event.Action.Muted == nil {
		return
	}
	native := event.JID.ToNonAD()
	chat := normalizeChat(native, types.EmptyJID, i.phoneForLID)
	current := i.mutes[chat]
	if native != chat {
		if alias, tracked := i.mutes[native]; tracked {
			i.muteAliases[chat] = native
			if alias.actionAt.After(current.actionAt) {
				current = alias
			}
			delete(i.mutes, native)
		}
	}
	var until int64
	if event.Action.GetMuted() {
		if end := event.Action.GetMuteEndTimestamp(); end < 0 {
			until = -1
		} else {
			until = end / 1000
		}
	}
	at := event.Timestamp
	if at.IsZero() {
		at = time.UnixMilli(0)
	}
	update := muteObservation{native: native, until: until, actionAt: at}
	if current.actionAt.After(at) {
		update = current
	}
	i.syncMuteSettings(chat, native, update.until)
	i.publishMute(chat, update)
}

// Whatsmeow persists mute updates under their native address. Keep existing
// PN/LID settings rows in step so a stale alias cannot re-mute after restart.
func (i *inbox) syncMuteSettings(chat, native types.JID, until int64) {
	settings := i.client.Store.ChatSettings
	if settings == nil {
		return
	}
	addresses := []types.JID{chat}
	if native != chat {
		addresses = append(addresses, native)
	} else if chat.Server == types.DefaultUserServer && i.lids != nil {
		if lid, err := i.lids.GetLIDForPN(i.ctx, chat); err == nil && lid.Server == types.HiddenUserServer && lid.User != "" {
			addresses = append(addresses, lid.ToNonAD())
		}
	}
	var mutedUntil time.Time
	switch {
	case until == -1:
		mutedUntil = store.MutedForever
	case until > 0:
		mutedUntil = time.Unix(until, 0)
	}
	for _, alias := range addresses {
		old, err := settings.GetChatSettings(i.ctx, alias)
		if err == nil && old.Found && muteUntilSeconds(old.MutedUntil) != until {
			_ = settings.PutMutedUntil(i.ctx, alias, mutedUntil)
		}
	}
}

func muteUntilSeconds(until time.Time) int64 {
	switch {
	case until == store.MutedForever:
		return -1
	case until.IsZero():
		return 0
	default:
		return until.Unix()
	}
}

func (i *inbox) publishMute(chat types.JID, observed muteObservation) {
	prior := i.mutes[chat]
	if observed.checkedNative.IsEmpty() {
		observed.checkedNative = prior.checkedNative
	}
	i.mutes[chat] = observed
	alias := i.muteAliases[chat]
	if i.session != nil && ((observed.fromStore && observed.until != 0) || !observed.actionAt.IsZero()) {
		i.session.muteTargets.Store(chat, observed.native)
	}
	if prior.native.IsEmpty() || prior.until != observed.until || observed.actionAt.After(prior.actionAt) {
		i.publishMuteForID(chat, observed)
		if !alias.IsEmpty() {
			i.publishMuteForID(alias, observed)
		}
	}
}

func (i *inbox) publishMuteForID(chat types.JID, observed muteObservation) {
	i.emit(core.Event{Provider: providerName, Mute: &core.MuteUpdate{ChatID: chat.String(), Until: observed.until}})
}
