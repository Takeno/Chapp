package whatsapp

import (
	"context"
	"os"
	"path/filepath"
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

func TestNormalizeMessage(t *testing.T) {
	contact := types.NewJID("39000000000", types.DefaultUserServer)
	lid := types.NewJID("12345", types.HiddenUserServer)
	group := types.NewJID("23456", types.GroupServer)
	timestamp := time.Unix(1_800_000_000, 0)
	for _, test := range []struct {
		name       string
		source     types.MessageSource
		content    *waE2E.Message
		wantChat   types.JID
		wantSender string
		wantText   string
	}{
		{"incoming direct", types.MessageSource{Chat: lid, Sender: lid, SenderAlt: contact}, &waE2E.Message{Conversation: proto.String("hi")}, contact, "Alex", "hi"},
		{"outgoing direct", types.MessageSource{Chat: lid, Sender: contact, RecipientAlt: contact, IsFromMe: true}, &waE2E.Message{Conversation: proto.String("hello")}, contact, "Tu", "hello"},
		{"group reply", types.MessageSource{Chat: group, Sender: lid, SenderAlt: contact, IsGroup: true}, &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("reply")}}, group, "Alex", "reply"},
		{"status broadcast", types.MessageSource{Chat: types.StatusBroadcastJID}, &waE2E.Message{Conversation: proto.String("skip")}, types.EmptyJID, "", ""},
		{"unsupported sticker", types.MessageSource{Chat: contact}, &waE2E.Message{StickerMessage: &waE2E.StickerMessage{}}, types.EmptyJID, "", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			message, ok := normalizeMessage(&events.Message{
				Info:    types.MessageInfo{MessageSource: test.source, ID: "native-id", PushName: "Alex", Timestamp: timestamp},
				Message: test.content,
			}, types.EmptyJID, nil)
			if test.wantChat.IsEmpty() {
				if ok {
					t.Fatalf("unexpected message: %+v", message)
				}
				return
			}
			if !ok || message.ID != "native-id" || message.ChatID != test.wantChat.String() || message.NativeChatID != test.source.Chat.String() || message.SenderID != test.source.Sender.String() || message.Text != test.wantText || message.Sender != test.wantSender || message.Outgoing != test.source.IsFromMe || message.Time != timestamp.Unix() {
				t.Fatalf("unexpected message: %+v", message)
			}
		})
	}
}

func TestTypingNormalizesDirectAliases(t *testing.T) {
	lid := types.NewJID("12345", types.HiddenUserServer)
	phone := types.NewJID("39000000000", types.DefaultUserServer)
	started, ok := normalizeTyping(&events.ChatPresence{
		MessageSource: types.MessageSource{Chat: lid, Sender: lid, SenderAlt: phone},
		State:         types.ChatPresenceComposing,
	}, nil)
	if !ok || !started.Active || started.ChatID != phone.String() || started.SenderID != phone.String() {
		t.Fatalf("unexpected composing event: %+v", started)
	}
	paused, ok := normalizeTyping(&events.ChatPresence{
		MessageSource: types.MessageSource{Chat: phone, Sender: phone, SenderAlt: lid},
		State:         types.ChatPresencePaused,
	}, nil)
	if !ok || paused.Active || paused.ChatID != started.ChatID || paused.SenderID != started.SenderID {
		t.Fatalf("unexpected paused event: %+v", paused)
	}
}

func TestTypingIgnoresOwnDeviceAndAudio(t *testing.T) {
	group := types.NewJID("98765", types.GroupServer)
	sender := types.NewJID("12345", types.HiddenUserServer)
	for _, evt := range []*events.ChatPresence{
		{MessageSource: types.MessageSource{Chat: group, Sender: sender, IsFromMe: true}, State: types.ChatPresenceComposing},
		{MessageSource: types.MessageSource{Chat: group, Sender: sender}, State: types.ChatPresenceComposing, Media: types.ChatPresenceMediaAudio},
	} {
		if typing, ok := normalizeTyping(evt, nil); ok {
			t.Fatalf("unexpected typing event: %+v", typing)
		}
	}
}

func TestReadPlanUsesGroupParticipantsAndNewestBoundary(t *testing.T) {
	group := types.NewJID("98765", types.GroupServer)
	sender := types.NewJID("12345", types.HiddenUserServer)
	other := types.NewJID("67890", types.HiddenUserServer)
	plan := planRead(group, []core.Message{
		{ID: "a", SenderID: "12345:4@lid", Time: 10},
		{ID: "b", SenderID: other.String(), Time: 20},
		{ID: "c", SenderID: sender.String(), Time: 30},
	})
	if len(plan.receipts) != 2 || plan.receipts[0].sender != sender || plan.receipts[1].sender != other || plan.receipts[0].chat != group || plan.receipts[1].chat != group || len(plan.receipts[0].ids) != 2 || plan.receipts[0].ids[0] != "a" || plan.receipts[0].ids[1] != "c" || len(plan.receipts[1].ids) != 1 || plan.receipts[1].ids[0] != "b" {
		t.Fatalf("unexpected receipts: %+v", plan.receipts)
	}
	mutation := plan.patch.Mutations[0]
	action := mutation.Value.GetMarkChatAsReadAction()
	messageRange := action.GetMessageRange()
	if !action.GetRead() || mutation.Index[1] != group.String() || messageRange.GetLastMessageTimestamp() != 30 || len(messageRange.GetMessages()) != 1 {
		t.Fatalf("unexpected read patch: %+v", action)
	}
	key := messageRange.GetMessages()[0].GetKey()
	if key.GetRemoteJID() != group.String() || key.GetParticipant() != sender.String() || key.GetID() != "c" || key.GetFromMe() {
		t.Fatalf("unexpected read key: %+v", key)
	}
}

func TestReadPlanSynchronizesLegacyGroupByTimestamp(t *testing.T) {
	group := types.NewJID("98765", types.GroupServer)
	plan := planRead(group, []core.Message{{ID: "old", Time: 42}})
	if len(plan.receipts) != 0 {
		t.Fatalf("unexpected group receipt without a sender: %+v", plan.receipts)
	}
	messageRange := plan.patch.Mutations[0].Value.GetMarkChatAsReadAction().GetMessageRange()
	if messageRange.GetLastMessageTimestamp() != 42 || len(messageRange.GetMessages()) != 0 {
		t.Fatalf("unexpected legacy boundary: %+v", messageRange)
	}
}

func TestReadPlanUsesNativeDirectChat(t *testing.T) {
	phone := types.NewJID("39000000000", types.DefaultUserServer)
	lid := types.NewJID("12345", types.HiddenUserServer)
	plan := planRead(phone, []core.Message{
		{ID: "legacy", Time: 10},
		{ID: "native", NativeChatID: lid.String(), SenderID: lid.String(), Time: 20},
	})
	if len(plan.receipts) != 2 || plan.receipts[0].chat != phone || plan.receipts[1].chat != lid || !plan.receipts[1].sender.IsEmpty() {
		t.Fatalf("unexpected direct receipts: %+v", plan.receipts)
	}
	mutation := plan.patch.Mutations[0]
	key := mutation.Value.GetMarkChatAsReadAction().GetMessageRange().GetMessages()[0].GetKey()
	if mutation.Index[1] != lid.String() || key.GetRemoteJID() != lid.String() || key.GetID() != "native" || key.GetParticipant() != "" {
		t.Fatalf("unexpected direct read patch: %+v", mutation)
	}
}

func TestOpenPrivateSessionStore(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "WhatsApp ?# session")
	db, err := openStore(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.GetFirstDevice(context.Background()); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, "session.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("session file mode is %o", info.Mode().Perm())
	}
}

func TestHistoryAndLiveMessageShareNativeID(t *testing.T) {
	ctx := context.Background()
	db, err := openStore(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	device, err := db.GetFirstDevice(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cache, err := core.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer cache.Close()

	var lastEvent core.Event
	emit := func(event core.Event) {
		t.Helper()
		lastEvent = event
		if err := cache.Apply(event); err != nil {
			t.Fatal(err)
		}
	}
	client := whatsmeow.NewClient(device, nil)
	inbox := newInbox(ctx, client, db.LIDMap, emit)
	phone := types.NewJID("39000000000", types.DefaultUserServer)
	lid := types.NewJID("12345", types.HiddenUserServer)
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	makeMessage := func(id string, at time.Time) *waHistorySync.HistorySyncMsg {
		return &waHistorySync.HistorySyncMsg{Message: &waWeb.WebMessageInfo{
			Key:              &waCommon.MessageKey{ID: proto.String(id)},
			Message:          &waE2E.Message{Conversation: proto.String("hello")},
			MessageTimestamp: proto.Uint64(uint64(at.Unix())),
		}}
	}
	recent := makeMessage("native-id", now.Add(-time.Hour))
	inbox.history(&waHistorySync.HistorySync{Conversations: []*waHistorySync.Conversation{{
		ID: proto.String(lid.String()), PnJID: proto.String(phone.String()), DisplayName: proto.String("Alex"),
		Messages: []*waHistorySync.HistorySyncMsg{recent, makeMessage("old-id", now.Add(-historyWindow-time.Hour))},
	}}}, now)
	if lastEvent.Typing != nil {
		t.Fatalf("history emitted a typing indicator: %+v", lastEvent.Typing)
	}
	live, err := client.ParseWebMessage(lid, recent.GetMessage())
	if err != nil {
		t.Fatal(err)
	}
	inbox.receive(live, false, "", types.EmptyJID)
	if typing := lastEvent.Typing; typing == nil || typing.Active || typing.ChatID != phone.String() || typing.SenderID != phone.String() {
		t.Fatalf("live message failed to clear the normalized typing indicator: %+v", typing)
	}
	chats, err := cache.Chats()
	if err != nil {
		t.Fatal(err)
	}
	if len(chats) != 1 || chats[0].ID != phone.String() || chats[0].Title != "Alex" || chats[0].Unread != 0 {
		t.Fatalf("unexpected chats: %+v", chats)
	}
	messages, err := cache.Messages(providerName, phone.String())
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 || messages[0].ID != "native-id" {
		t.Fatalf("unexpected messages: %+v", messages)
	}
}
