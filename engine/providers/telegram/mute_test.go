package telegram

import (
	"math"
	"testing"

	"chapp/core"
	"github.com/gotd/td/tg"
)

func TestTelegramMuteRequestPreservesNotificationSettings(t *testing.T) {
	var current tg.PeerNotifySettings
	current.SetShowPreviews(false)
	current.SetSilent(true)
	current.SetOtherSound(&tg.NotificationSoundRingtone{ID: 31})
	current.SetStoriesMuted(false)
	current.SetStoriesHideSender(true)
	current.SetStoriesOtherSound(&tg.NotificationSoundRingtone{ID: 32})

	settings := muteRequestSettings(&current, 0)
	if until, ok := settings.GetMuteUntil(); !ok || until != 0 {
		t.Fatalf("explicit unmute = (%d, %t)", until, ok)
	}
	if previews, ok := settings.GetShowPreviews(); !ok || previews {
		t.Fatalf("show previews = (%t, %t)", previews, ok)
	}
	if silent, ok := settings.GetSilent(); !ok || !silent {
		t.Fatalf("silent = (%t, %t)", silent, ok)
	}
	if sound, ok := settings.GetSound(); !ok || sound != current.OtherSound {
		t.Fatalf("sound = (%v, %t)", sound, ok)
	}
	if muted, ok := settings.GetStoriesMuted(); !ok || muted {
		t.Fatalf("stories muted = (%t, %t)", muted, ok)
	}
	if hideSender, ok := settings.GetStoriesHideSender(); !ok || !hideSender {
		t.Fatalf("stories hide sender = (%t, %t)", hideSender, ok)
	}
	if sound, ok := settings.GetStoriesSound(); !ok || sound != current.StoriesOtherSound {
		t.Fatalf("story sound = (%v, %t)", sound, ok)
	}
}

func TestTelegramMuteStateKeepsLiveOverridesAheadOfSnapshots(t *testing.T) {
	var state muteState
	var events []core.MuteUpdate
	emit := func(e core.Event) { events = append(events, *e.Mute) }
	var inherited, unmuted, forever tg.PeerNotifySettings
	unmuted.SetMuteUntil(0)
	forever.SetMuteUntil(math.MaxInt32)

	state.applyDefault(notifyGroups, &forever, latestMuteRevision, emit)
	start := state.snapshot()
	state.applyPeer("chat:1", notifyGroups, &inherited, start, emit)
	state.applyPeer("channel:2", notifyGroups, &unmuted, latestMuteRevision, emit)
	state.applyPeer("channel:2", notifyGroups, &inherited, start, emit)
	state.applyDefault(notifyGroups, &unmuted, latestMuteRevision, emit)
	want := []core.MuteUpdate{
		{ChatID: "chat:1", Until: -1},
		{ChatID: "channel:2", Until: 0},
		{ChatID: "chat:1", Until: 0},
	}
	if len(events) != len(want) {
		t.Fatalf("mute events = %+v, want %+v", events, want)
	}
	for i := range want {
		if events[i] != want[i] {
			t.Fatalf("mute events = %+v, want %+v", events, want)
		}
	}
}

func TestTelegramMuteWriteSupersedesAnOverlappingSnapshot(t *testing.T) {
	var state muteState
	var events []core.MuteUpdate
	emit := func(e core.Event) { events = append(events, *e.Mute) }
	var unmuted, forever tg.PeerNotifySettings
	unmuted.SetMuteUntil(0)
	forever.SetMuteUntil(math.MaxInt32)

	state.beginWrite("user:1")
	beforeWrite := state.snapshot()
	state.applyPeer("user:1", notifyPrivate, &unmuted, beforeWrite, emit)
	state.finishWrite("user:1", notifyPrivate, &forever, beforeWrite, emit)
	state.applyPeer("user:1", notifyPrivate, &unmuted, beforeWrite, emit)
	if len(events) != 1 || events[0].Until != -1 {
		t.Fatalf("mute events = %+v, want the confirmed indefinite mute", events)
	}
}

func TestTelegramMuteReconnectRejectsInFlightDialogSnapshots(t *testing.T) {
	var state muteState
	var events []core.MuteUpdate
	emit := func(e core.Event) { events = append(events, *e.Mute) }
	var muted, unmuted tg.PeerNotifySettings
	muted.SetMuteUntil(math.MaxInt32)
	unmuted.SetMuteUntil(0)

	state.applyPeer("chat:1", notifyGroups, &muted, latestMuteRevision, emit)
	beforeReconnect := state.snapshot()
	state.reconnected.Store(true)
	if known, _ := state.peerState("chat:1", notifyGroups, emit); known {
		t.Fatal("old connection's mute was treated as freshly observed")
	}
	state.applyPeer("chat:1", notifyGroups, &unmuted, beforeReconnect, emit)
	if len(events) != 1 {
		t.Fatalf("mute events after delayed snapshot = %+v", events)
	}
	state.applyPeer("chat:1", notifyGroups, &unmuted, state.snapshot(), emit)
	if len(events) != 2 || events[1].Until != 0 {
		t.Fatalf("mute events after reconnect = %+v, want an unmute", events)
	}
}
