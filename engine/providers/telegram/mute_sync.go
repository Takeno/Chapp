package telegram

import (
	"context"
	"time"

	"chapp/core"
	gotd "github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
)

const muteLookupTimeout = 750 * time.Millisecond
const cachedMuteBatchSize = 50

var notifyScopes = [...]struct {
	scope notifyScope
	peer  tg.InputNotifyPeerClass
}{
	{notifyPrivate, &tg.InputNotifyUsers{}},
	{notifyGroups, &tg.InputNotifyChats{}},
	{notifyBroadcasts, &tg.InputNotifyBroadcasts{}},
}

func (p *Provider) SetCachedChats(chatIDs []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cachedChats = append([]string(nil), chatIDs...)
}

func (c *connection) muteAccountReady() bool {
	if c.client.ID() == 0 || c.runCtx.Err() != nil {
		return false
	}
	// The engine's synchronous account binding cancels Run on mismatch.
	c.muteBind.Do(func() { c.publish(core.Event{}) })
	return c.runCtx.Err() == nil
}

func (c *connection) registerMutes(dispatcher tg.UpdateDispatcher) {
	dispatcher.OnNotifySettings(func(ctx context.Context, entities tg.Entities, update *tg.UpdateNotifySettings) error {
		if c.muteAccountReady() {
			c.applyNotifySettings(ctx, entities, update)
		}
		return nil
	})
}

func (c *connection) applyNotifySettings(ctx context.Context, entities tg.Entities, update *tg.UpdateNotifySettings) {
	switch peer := update.Peer.(type) {
	case *tg.NotifyPeer:
		c.mutes.applyPeer(chatID(peer.Peer), c.notifyScope(ctx, entities, peer.Peer), &update.NotifySettings, latestMuteRevision, c.publish)
	case *tg.NotifyUsers:
		c.mutes.applyDefault(notifyPrivate, &update.NotifySettings, latestMuteRevision, c.publish)
	case *tg.NotifyChats:
		c.mutes.applyDefault(notifyGroups, &update.NotifySettings, latestMuteRevision, c.publish)
	case *tg.NotifyBroadcasts:
		c.mutes.applyDefault(notifyBroadcasts, &update.NotifySettings, latestMuteRevision, c.publish)
	}
}

func (c *connection) readMuteDefault(ctx context.Context, scope notifyScope) {
	if scope == notifyUnknown || c.mutes.hasDefault(scope) {
		return
	}
	asOf := c.mutes.snapshot()
	settings, err := c.client.API().AccountGetNotifySettings(ctx, notifyScopes[scope-notifyPrivate].peer)
	if err == nil {
		c.mutes.applyDefault(scope, settings, asOf, c.publish)
	}
}

func (c *connection) syncMuteDefaults(ctx context.Context) {
	if !c.muteAccountReady() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	for _, scope := range notifyScopes {
		c.readMuteDefault(ctx, scope.scope)
	}
}

func (c *connection) syncMessageMute(ctx context.Context, entities tg.Entities, peer tg.PeerClass) {
	if !c.muteAccountReady() {
		return
	}
	id := chatID(peer)
	scope := c.notifyScope(ctx, entities, peer)
	known, inherits := c.mutes.peerState(id, scope, c.publish)
	if known && (!inherits || scope == notifyUnknown || c.mutes.hasDefault(scope)) {
		return
	}
	if time.Now().UnixNano() < c.muteRetryAt.Load() {
		return
	}
	// Unknown incoming peers can predate the recent inbox snapshot. Bound the
	// synchronous lookup and leave the last stored state in place on failure.
	select {
	case c.muteLookups <- struct{}{}:
		defer func() { <-c.muteLookups }()
	default:
		return
	}
	ctx, cancel := context.WithTimeout(ctx, muteLookupTimeout)
	defer cancel()
	if !known {
		asOf := c.mutes.snapshot()
		input, err := c.inputPeer(ctx, peer)
		if err != nil {
			c.delayMuteLookups()
			return
		}
		settings, err := c.client.API().AccountGetNotifySettings(ctx, &tg.InputNotifyPeer{Peer: input})
		if err != nil {
			c.delayMuteLookups()
			return
		}
		c.mutes.applyPeer(id, scope, settings, asOf, c.publish)
		_, explicit := settings.GetMuteUntil()
		inherits = !explicit
	}
	if inherits {
		c.readMuteDefault(ctx, scope)
	}
}

func (c *connection) delayMuteLookups() {
	c.muteRetryAt.Store(time.Now().Add(2 * time.Second).UnixNano())
}

func (c *connection) onMuteConnect(state gotd.ConnectionState) {
	if state == gotd.ConnectionStateReady && c.muteConnected.Swap(true) {
		c.mutes.reconnected.Store(true)
		c.queueMuteRefresh()
	}
}

func (c *connection) queueMuteRefresh() {
	select {
	case c.muteRefresh <- struct{}{}:
	default:
	}
}

func (c *connection) runMuteRefresh(ctx context.Context, cached []string) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.muteRefresh:
		}
		refreshCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		c.syncMuteDefaults(refreshCtx)
		c.refreshCachedMutes(refreshCtx, append(c.mutes.stalePeers(), cached...))
		cancel()
	}
}

func (c *connection) refreshCachedMutes(ctx context.Context, ids []string) {
	if !c.muteAccountReady() {
		return
	}
	seen := make(map[string]bool)
	for start := 0; start < len(ids) && ctx.Err() == nil; start += cachedMuteBatchSize {
		var peers []tg.InputDialogPeerClass
		for _, id := range ids[start:min(start+cachedMuteBatchSize, len(ids))] {
			known, _ := c.mutes.peerState(id, notifyUnknown, c.publish)
			if seen[id] || known {
				continue
			}
			seen[id] = true
			peer := parseChatID(id)
			if peer == nil {
				continue
			}
			input, err := c.cachedInputPeer(ctx, peer)
			if err == nil && input != nil {
				peers = append(peers, &tg.InputDialogPeer{Peer: input})
			}
		}
		if len(peers) == 0 {
			continue
		}
		asOf := c.mutes.snapshot()
		result, err := c.client.API().MessagesGetPeerDialogs(ctx, peers)
		if err != nil {
			continue
		}
		entities := tg.EntitiesFrom(result.Users, result.Chats)
		for _, value := range result.Dialogs {
			if dialog, ok := value.(*tg.Dialog); ok {
				c.observeDialogMute(ctx, entities, dialog, asOf)
			}
		}
	}
}

func (c *connection) observeDialogMute(ctx context.Context, entities tg.Entities, dialog *tg.Dialog, asOf uint64) {
	c.mutes.applyPeer(chatID(dialog.Peer), c.notifyScope(ctx, entities, dialog.Peer), &dialog.NotifySettings, asOf, c.publish)
}
