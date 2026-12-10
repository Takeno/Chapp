package whatsapp

import (
	"context"
	"testing"
	"time"

	"chapp/core"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestEditUsesNativeChatAndValidatesWindow(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	original := core.Message{ID: "original-id", ChatID: "39000000000@s.whatsapp.net", NativeChatID: "12345@lid", Outgoing: true, Time: now.Add(-14 * time.Minute).Unix()}
	if chat, err := validateEdit(original, "corrected", now); err != nil || chat.String() != "12345@lid" {
		t.Fatalf("edit target = %v, %v", chat, err)
	}
	legacy := original
	legacy.NativeChatID = ""
	if chat, err := validateEdit(legacy, "corrected", now); err != nil || chat.String() != original.ChatID {
		t.Fatalf("legacy edit target = %v, %v", chat, err)
	}
	for _, test := range []struct {
		name   string
		change func(*core.Message)
	}{
		{"incoming", func(m *core.Message) { m.Outgoing = false }},
		{"expired", func(m *core.Message) { m.Time = now.Add(-15 * time.Minute).Unix() }},
		{"missing timestamp", func(m *core.Message) { m.Time = 0 }},
		{"missing message ID", func(m *core.Message) { m.ID = "" }},
		{"different chat type", func(m *core.Message) { m.NativeChatID = "23456@g.us" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			message := original
			test.change(&message)
			if _, err := validateEdit(message, "corrected", now); err == nil {
				t.Fatal("accepted invalid edit")
			}
		})
	}
}

func TestLiveAndBackfilledEditTargetOriginalMessage(t *testing.T) {
	ctx := context.Background()
	cache, err := core.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer cache.Close()
	db, err := openStore(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	device, err := db.GetFirstDevice(ctx)
	if err != nil {
		t.Fatal(err)
	}
	client := whatsmeow.NewClient(device, nil)
	group := types.NewJID("23456", types.GroupServer)
	sender := types.NewJID("12345", types.HiddenUserServer)
	source := types.MessageSource{Chat: group, Sender: sender, IsGroup: true}
	inbox := newInbox(ctx, client, db.LIDMap, func(event core.Event) {
		t.Helper()
		if event.Message.Edited && (!event.EditOnly || event.Chat != nil || event.Typing != nil) {
			t.Fatalf("edit produced a new-message event: %+v", event)
		}
		if err := cache.Apply(event); err != nil {
			t.Fatal(err)
		}
	})
	text := func(body string) *waE2E.Message { return &waE2E.Message{Conversation: proto.String(body)} }
	inbox.receive(&events.Message{Info: types.MessageInfo{MessageSource: source, ID: "original", Timestamp: time.Unix(10, 0)}, Message: text("before")}, false, "Group", types.EmptyJID)
	inbox.receive(&events.Message{Info: types.MessageInfo{MessageSource: source, ID: "next", Timestamp: time.Unix(11, 0)}, Message: text("next message")}, false, "Group", types.EmptyJID)
	edit := client.BuildEdit(group, "original", text("after live edit"))
	live := (&events.Message{Info: types.MessageInfo{MessageSource: source, ID: "transport", Timestamp: time.Unix(20, 0)}, RawMessage: edit}).UnwrapRaw()
	inbox.receive(live, false, "", types.EmptyJID)
	afterLive, err := cache.Messages(providerName, group.String())
	if err != nil {
		t.Fatal(err)
	}
	if len(afterLive) != 2 || afterLive[0].ID != "original" || afterLive[0].Text != "after live edit" || afterLive[0].Time != 10 {
		t.Fatalf("unexpected messages after live edit: %+v", afterLive)
	}
	backfill := func(id string, at uint64, message *waE2E.Message) *waHistorySync.HistorySyncMsg {
		return &waHistorySync.HistorySyncMsg{Message: &waWeb.WebMessageInfo{
			Key:     &waCommon.MessageKey{ID: proto.String(id), Participant: proto.String(sender.String())},
			Message: message, MessageTimestamp: proto.Uint64(at),
		}}
	}
	inbox.history(&waHistorySync.HistorySync{Conversations: []*waHistorySync.Conversation{{
		ID: proto.String(group.String()), Messages: []*waHistorySync.HistorySyncMsg{
			backfill("known-edit-envelope", 30, client.BuildEdit(group, "original", text("after synced edit"))),
			backfill("new-edit-envelope", 32, client.BuildEdit(group, "backfilled", text("edited before backfill"))),
			backfill("backfilled", 31, text("original backfill")),
		},
	}}}, time.Unix(40, 0))
	unknown := (&events.Message{Info: types.MessageInfo{MessageSource: source, ID: "unknown-envelope", Timestamp: time.Unix(40, 0)}, RawMessage: client.BuildEdit(group, "unknown", text("not a new message"))}).UnwrapRaw()
	inbox.receive(unknown, false, "", types.EmptyJID)
	messages, err := cache.Messages(providerName, group.String())
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 3 || messages[0].ID != "original" || messages[0].Time != 10 || messages[0].Text != "after synced edit" || !messages[0].Edited || messages[1].ID != "next" || messages[2].ID != "backfilled" || messages[2].Time != 31 || messages[2].Text != "edited before backfill" || !messages[2].Edited {
		t.Fatalf("unexpected messages after edits: %+v", messages)
	}
}

func TestEditWithoutTargetIsNotANewMessage(t *testing.T) {
	chat := types.NewJID("12345", types.HiddenUserServer)
	info := types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: chat}, ID: "transport", Timestamp: time.Unix(20, 0), Edit: types.EditAttributeMessageEdit}
	evt := &events.Message{Info: info, Message: &waE2E.Message{Conversation: proto.String("edit with no target")}}
	if message, ok := normalizeMessage(evt, types.EmptyJID, nil); ok {
		t.Fatalf("accepted edit without target: %+v", message)
	}
}
