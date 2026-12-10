package telegram

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"chapp/core"
	"github.com/gotd/td/tg"
)

type notifyScope uint8

const (
	notifyUnknown notifyScope = iota
	notifyPrivate
	notifyGroups
	notifyBroadcasts
)

const latestMuteRevision = math.MaxUint64

type muteSetting struct {
	until    int
	set      bool
	revision uint64
}

type peerMute struct {
	muteSetting
	scope          notifyScope
	published      bool
	publishedUntil int64
}

type muteState struct {
	mu          sync.Mutex
	revision    uint64
	staleBefore uint64
	defaults    [notifyBroadcasts + 1]muteSetting
	peers       map[string]peerMute
	writing     string
	reconnected atomic.Bool
}

func (s *muteState) snapshot() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.checkConnection()
	return s.revision
}

func (s *muteState) checkConnection() {
	if s.reconnected.Swap(false) {
		s.revision++
		s.staleBefore = s.revision
	}
}

func (s *muteState) applyPeer(id string, scope notifyScope, settings *tg.PeerNotifySettings, asOf uint64, emit func(core.Event)) {
	if id == "" || settings == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.checkConnection()
	record := s.peers[id]
	if asOf < record.revision || asOf < s.staleBefore || (id == s.writing && asOf != latestMuteRevision) {
		return
	}
	s.savePeer(id, record, scope, settings, emit)
}

func (s *muteState) savePeer(id string, record peerMute, scope notifyScope, settings *tg.PeerNotifySettings, emit func(core.Event)) {
	if s.peers == nil {
		s.peers = make(map[string]peerMute)
	}
	s.revision++
	until, set := settings.GetMuteUntil()
	record.muteSetting = muteSetting{until: until, set: set, revision: s.revision}
	if scope != notifyUnknown {
		record.scope = scope
	}
	s.peers[id] = s.publishIfChanged(id, record, emit)
}

func (s *muteState) applyDefault(scope notifyScope, settings *tg.PeerNotifySettings, asOf uint64, emit func(core.Event)) {
	if scope == notifyUnknown || settings == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.checkConnection()
	if asOf < s.defaults[scope].revision || asOf < s.staleBefore {
		return
	}
	s.revision++
	until, _ := settings.GetMuteUntil()
	s.defaults[scope] = muteSetting{until: until, set: true, revision: s.revision}
	for id, record := range s.peers {
		if id != s.writing && record.scope == scope && !record.set && record.revision >= s.staleBefore {
			s.peers[id] = s.publishIfChanged(id, record, emit)
		}
	}
}

func (s *muteState) beginWrite(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writing = id
}

func (s *muteState) finishWrite(id string, scope notifyScope, settings *tg.PeerNotifySettings, asOf uint64, emit func(core.Event)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.checkConnection()
	s.writing = ""
	record, ok := s.peers[id]
	if settings != nil && record.revision <= asOf {
		s.savePeer(id, record, scope, settings, emit)
	} else if ok && record.revision >= s.staleBefore {
		s.peers[id] = s.publishIfChanged(id, record, emit)
	}
}

// Keep mute publication ordered with the mutations that produced it. A dialog
// RPC may finish after a live update or a successful write for the same peer.
func (s *muteState) publishIfChanged(id string, record peerMute, emit func(core.Event)) peerMute {
	setting := record.muteSetting
	if !setting.set {
		setting = s.defaults[record.scope]
		if !setting.set || setting.revision < s.staleBefore {
			return record
		}
	}
	until := int64(setting.until)
	if until == math.MaxInt32 {
		until = -1
	} else if until <= time.Now().Unix() {
		until = 0
	}
	if !record.published || record.publishedUntil != until {
		emit(core.Event{Mute: &core.MuteUpdate{ChatID: id, Until: until}})
		record.published = true
		record.publishedUntil = until
	}
	return record
}

func (s *muteState) peerState(id string, scope notifyScope, emit func(core.Event)) (known, inherits bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.checkConnection()
	record, ok := s.peers[id]
	if !ok || record.revision < s.staleBefore {
		return false, false
	}
	if scope != notifyUnknown && record.scope != scope {
		record.scope = scope
		if id != s.writing {
			record = s.publishIfChanged(id, record, emit)
		}
		s.peers[id] = record
	}
	return true, !record.set
}

func (s *muteState) hasDefault(scope notifyScope) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.checkConnection()
	setting := s.defaults[scope]
	return setting.set && setting.revision >= s.staleBefore
}

func (s *muteState) stalePeers() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.checkConnection()
	var ids []string
	for id, record := range s.peers {
		if record.revision < s.staleBefore {
			ids = append(ids, id)
		}
	}
	return ids
}

func (c *connection) notifyScope(ctx context.Context, entities tg.Entities, peer tg.PeerClass) notifyScope {
	switch peer := peer.(type) {
	case *tg.PeerUser:
		return notifyPrivate
	case *tg.PeerChat:
		return notifyGroups
	case *tg.PeerChannel:
		channel := entities.Channels[peer.ChannelID]
		if channel == nil {
			channel, _, _ = c.cache.FindChannel(ctx, peer.ChannelID)
		}
		if channel != nil {
			if channel.Broadcast {
				return notifyBroadcasts
			}
			if channel.Megagroup || channel.Gigagroup {
				return notifyGroups
			}
		}
	}
	return notifyUnknown
}

func (p *Provider) SetMute(ctx context.Context, id string, until int64) error {
	if until < -1 || until >= math.MaxInt32 {
		return errors.New("Scadenza del silenziamento Telegram non valida")
	}
	c, peer, err := p.connectedPeer(ctx, id)
	if err != nil {
		return err
	}
	if !c.muteAccountReady() {
		return errors.New("Telegram non è connesso")
	}
	select {
	case c.muteWrites <- struct{}{}:
		defer func() { <-c.muteWrites }()
	case <-ctx.Done():
		return ctx.Err()
	}
	c.mutes.beginWrite(id)
	var confirmedSettings *tg.PeerNotifySettings
	var asOf uint64
	defer func() {
		c.mutes.finishWrite(id, c.notifyScope(ctx, tg.Entities{}, parseChatID(id)), confirmedSettings, asOf, c.publish)
	}()
	target := &tg.InputNotifyPeer{Peer: peer}
	api := c.client.API()
	current, err := api.AccountGetNotifySettings(ctx, target)
	if err != nil {
		return fmt.Errorf("Lettura delle notifiche Telegram: %w", err)
	}
	nativeUntil := int(until)
	if until == -1 {
		nativeUntil = math.MaxInt32
	}
	settings := muteRequestSettings(current, nativeUntil)
	asOf = c.mutes.snapshot()
	confirmed, err := api.AccountUpdateNotifySettings(ctx, &tg.AccountUpdateNotifySettingsRequest{
		Peer: target, Settings: settings,
	})
	if err != nil {
		return fmt.Errorf("Aggiornamento delle notifiche Telegram: %w", err)
	}
	if !confirmed {
		return errors.New("Telegram non ha confermato le impostazioni delle notifiche")
	}
	current.SetMuteUntil(nativeUntil)
	confirmedSettings = current
	return nil
}

func muteRequestSettings(current *tg.PeerNotifySettings, until int) tg.InputPeerNotifySettings {
	var settings tg.InputPeerNotifySettings
	settings.SetMuteUntil(until)
	if value, ok := current.GetShowPreviews(); ok {
		settings.SetShowPreviews(value)
	}
	if value, ok := current.GetSilent(); ok {
		settings.SetSilent(value)
	}
	// The Desktop API identity uses the "other" sound. The write schema has
	// only one sound per device category, and cannot set iOS or Android sounds.
	if value, ok := current.GetOtherSound(); ok {
		settings.SetSound(value)
	}
	if value, ok := current.GetStoriesMuted(); ok {
		settings.SetStoriesMuted(value)
	}
	if value, ok := current.GetStoriesHideSender(); ok {
		settings.SetStoriesHideSender(value)
	}
	if value, ok := current.GetStoriesOtherSound(); ok {
		settings.SetStoriesSound(value)
	}
	return settings
}
