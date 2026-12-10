package whatsapp

import (
	"slices"
	"testing"
	"time"

	"chapp/core"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waAdv"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

func TestLoadMuteSettingsForExistingWhatsAppDevice(t *testing.T) {
	dir := t.TempDir()
	ctx := t.Context()
	db, err := openStore(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	device := db.NewDevice()
	self := types.NewADJID("39000", 0, 1)
	device.ID = &self
	device.Account = &waAdv.ADVSignedDeviceIdentity{
		Details: []byte{}, AccountSignature: make([]byte, 64), AccountSignatureKey: make([]byte, 32), DeviceSignature: make([]byte, 64),
	}
	if err := device.Save(ctx); err != nil {
		t.Fatal(err)
	}
	phone := types.NewJID("39001", types.DefaultUserServer)
	lid := types.NewJID("19", types.HiddenUserServer)
	group := types.NewJID("123", types.GroupServer)
	other := types.NewJID("124", types.GroupServer)
	expiration := time.Now().Add(time.Hour).Truncate(time.Second)
	if err := db.LIDMap.PutLIDMapping(ctx, lid, phone); err != nil {
		t.Fatal(err)
	}
	if err := device.ChatSettings.PutMutedUntil(ctx, lid, store.MutedForever); err != nil {
		t.Fatal(err)
	}
	if err := device.ChatSettings.PutMutedUntil(ctx, group, expiration); err != nil {
		t.Fatal(err)
	}
	if err := device.ChatSettings.PutMutedUntil(ctx, other, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := device.ChatSettings.PutPinned(ctx, group, true); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = openStore(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	device, err = db.GetFirstDevice(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := make(map[string]int64)
	in := newInbox(ctx, whatsmeow.NewClient(device, nil), db.LIDMap, func(e core.Event) {
		if e.Mute == nil || e.Chat != nil || e.Message != nil {
			t.Fatalf("want standalone mute event, got %+v", e)
		}
		got[e.Mute.ChatID] = e.Mute.Until
	})
	in.loadMutes([]string{phone.String(), group.String(), other.String(), lid.String()})
	unmuted, present := got[other.String()]
	if len(got) != 4 || got[phone.String()] != -1 || got[lid.String()] != -1 || got[group.String()] != expiration.Unix() || !present || unmuted != 0 {
		t.Fatalf("unexpected startup mutes: %v", got)
	}
	settings, err := device.ChatSettings.GetChatSettings(ctx, group)
	if err != nil || !settings.Pinned || !settings.MutedUntil.Equal(expiration) {
		t.Fatalf("read changed native chat settings: %+v, %v", settings, err)
	}
}

func TestWhatsAppMuteHistoryYieldsToAppStateAcrossAliases(t *testing.T) {
	ctx := t.Context()
	db, err := openStore(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	self := types.NewADJID("39000", 0, 1)
	device := db.NewDevice()
	device.ID = &self
	device.Account = &waAdv.ADVSignedDeviceIdentity{
		Details: []byte{}, AccountSignature: make([]byte, 64), AccountSignatureKey: make([]byte, 32), DeviceSignature: make([]byte, 64),
	}
	if err := device.Save(ctx); err != nil {
		t.Fatal(err)
	}
	phone := types.NewJID("39001", types.DefaultUserServer)
	lid := types.NewJID("19", types.HiddenUserServer)
	group := types.NewJID("123", types.GroupServer)
	now := time.Now().Truncate(time.Second)
	var got []core.MuteUpdate
	in := newInbox(ctx, whatsmeow.NewClient(device, nil), db.LIDMap, func(e core.Event) {
		if e.Mute != nil {
			got = append(got, *e.Mute)
		}
	})
	in.history(&waHistorySync.HistorySync{Conversations: []*waHistorySync.Conversation{
		{ID: new(lid.String()), PnJID: new(phone.String()), MuteEndTime: new(^uint64(0))},
		{ID: new(group.String()), MuteEndTime: new(uint64(now.Add(time.Hour).Unix()))},
	}}, now)
	unmute := &events.Mute{JID: phone, Timestamp: now, Action: &waSyncAction.MuteAction{Muted: new(false)}}
	// The SDK writes each mutation's native row before dispatching its event.
	if err := device.ChatSettings.PutMutedUntil(ctx, lid, store.MutedForever); err != nil {
		t.Fatal(err)
	}
	if err := device.ChatSettings.PutArchived(ctx, lid, true); err != nil {
		t.Fatal(err)
	}
	if err := device.ChatSettings.PutMutedUntil(ctx, phone, time.Time{}); err != nil {
		t.Fatal(err)
	}
	in.applyMute(unmute)
	staleTimestamp := now.Add(-time.Minute)
	if err := device.ChatSettings.PutMutedUntil(ctx, lid, store.MutedForever); err != nil {
		t.Fatal(err)
	}
	in.applyMute(&events.Mute{JID: lid, Timestamp: staleTimestamp, FromFullSync: true,
		Action: &waSyncAction.MuteAction{Muted: new(true), MuteEndTimestamp: new(int64(-1))}})
	in.history(&waHistorySync.HistorySync{Conversations: []*waHistorySync.Conversation{
		{ID: new(lid.String()), MuteEndTime: new(^uint64(0))},
		{ID: new(group.String())},
	}}, now)
	timedUntil := now.Add(2 * time.Hour)
	in.applyMute(&events.Mute{JID: group, Timestamp: now,
		Action: &waSyncAction.MuteAction{Muted: new(true), MuteEndTimestamp: new(timedUntil.UnixMilli())}})
	want := []core.MuteUpdate{
		{ChatID: phone.String(), Until: -1}, {ChatID: group.String(), Until: now.Add(time.Hour).Unix()},
		{ChatID: phone.String(), Until: 0}, {ChatID: group.String(), Until: timedUntil.Unix()},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("mute updates = %+v, want %+v", got, want)
	}
	settings, err := device.ChatSettings.GetChatSettings(ctx, lid)
	if err != nil || !settings.Archived || !settings.MutedUntil.IsZero() {
		t.Fatalf("unexpected aliased WhatsApp settings after unmuting: %+v, %v", settings, err)
	}
	got = nil
	reconnected := newInbox(ctx, whatsmeow.NewClient(device, nil), db.LIDMap, in.emit)
	reconnected.loadMutes([]string{phone.String(), group.String()})
	if !slices.Contains(got, core.MuteUpdate{ChatID: phone.String(), Until: 0}) ||
		slices.Contains(got, core.MuteUpdate{ChatID: phone.String(), Until: -1}) {
		t.Fatalf("older alias survived reconnect: %+v", got)
	}
}

func TestWhatsAppLoadsNativeMuteWhenMessageRevealsAlias(t *testing.T) {
	ctx := t.Context()
	db, err := openStore(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	self := types.NewADJID("39000", 0, 1)
	device := db.NewDevice()
	device.ID = &self
	device.Account = &waAdv.ADVSignedDeviceIdentity{
		Details: []byte{}, AccountSignature: make([]byte, 64), AccountSignatureKey: make([]byte, 32), DeviceSignature: make([]byte, 64),
	}
	if err := device.Save(ctx); err != nil {
		t.Fatal(err)
	}
	phone := types.NewJID("39001", types.DefaultUserServer)
	lid := types.NewJID("19", types.HiddenUserServer)
	if err := device.ChatSettings.PutMutedUntil(ctx, lid, store.MutedForever); err != nil {
		t.Fatal(err)
	}
	var got []core.Event
	in := newInbox(ctx, whatsmeow.NewClient(device, nil), db.LIDMap, func(e core.Event) {
		got = append(got, e)
	})
	in.loadMutes([]string{phone.String()})
	// The SDK learns the mapping from the incoming message envelope.
	if err := db.LIDMap.PutLIDMapping(ctx, lid, phone); err != nil {
		t.Fatal(err)
	}
	in.receive(&events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: lid, Sender: lid, SenderAlt: phone},
			ID:            "incoming", Timestamp: time.Now(),
		},
		Message: &waE2E.Message{Conversation: new("hello")},
	}, false, "", types.EmptyJID)
	if len(got) != 2 || got[0].Mute == nil || got[0].Mute.ChatID != phone.String() || got[0].Mute.Until != -1 ||
		got[1].Message == nil || got[1].Message.ChatID != phone.String() {
		t.Fatalf("mute update should precede the incoming message: %+v", got)
	}
}

func TestWhatsAppMuteWritesOnlyNativeMutePatch(t *testing.T) {
	chat := types.NewJID("19", types.HiddenUserServer)
	for _, test := range []struct {
		until, nativeEnd int64
		muted            bool
	}{
		{until: 0},
		{until: -1, nativeEnd: -1, muted: true},
		{until: 1850000000, nativeEnd: 1850000000000, muted: true},
	} {
		patch := buildMutePatch(chat, test.until)
		if patch.Type != appstate.WAPatchRegularHigh || len(patch.Mutations) != 1 {
			t.Fatalf("unexpected patch: %+v", patch)
		}
		mutation := patch.Mutations[0]
		action := mutation.Value.GetMuteAction()
		if !slices.Equal(mutation.Index, []string{appstate.IndexMute, chat.String()}) ||
			action.GetMuted() != test.muted || action.GetMuteEndTimestamp() != test.nativeEnd {
			t.Fatalf("unexpected mute mutation for %d: %+v", test.until, mutation)
		}
	}
}
