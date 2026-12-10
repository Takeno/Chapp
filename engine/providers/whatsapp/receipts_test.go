package whatsapp

import (
	"context"
	"slices"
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

func TestOutgoingReadUsesPrivateCanonicalChatAndAllNativeIDs(t *testing.T) {
	lid := types.NewJID("12345", types.HiddenUserServer)
	phone := types.NewJID("39000000000", types.DefaultUserServer)
	evt := &events.Receipt{
		MessageSource: types.MessageSource{Chat: lid, Sender: lid, SenderAlt: phone},
		MessageIDs:    []types.MessageID{"m1", "", "m2", "m1"},
		Timestamp:     time.Unix(1_800_000_100, 0), Type: types.ReceiptTypeRead,
	}
	read := normalizeOutgoingRead(evt, nil)
	if read == nil || read.ChatID != phone.String() || read.ReadAt != 1_800_000_100 || !slices.Equal(read.MessageIDs, []string{"m1", "m2"}) {
		t.Fatalf("unexpected receipt: %+v", read)
	}
	evt.SenderAlt = types.EmptyJID
	read = normalizeOutgoingRead(evt, func(jid types.JID) types.JID {
		if jid != lid {
			t.Fatalf("unexpected LID lookup for %s", jid)
		}
		return phone
	})
	if read == nil || read.ChatID != phone.String() {
		t.Fatalf("LID cache was not used: %+v", read)
	}
}

func TestOutgoingReadIgnoresDeliveryOwnDevicesAndGroupParticipants(t *testing.T) {
	peer := types.NewJID("12345", types.HiddenUserServer)
	for _, test := range []struct {
		name   string
		change func(*events.Receipt)
	}{
		{"delivery", func(r *events.Receipt) { r.Type = types.ReceiptTypeDelivered }},
		{"played", func(r *events.Receipt) { r.Type = types.ReceiptTypePlayed }},
		{"read-self", func(r *events.Receipt) { r.Type = types.ReceiptTypeReadSelf }},
		{"own device read", func(r *events.Receipt) { r.IsFromMe = true }},
		{"group", func(r *events.Receipt) { r.Chat = types.NewJID("111", types.GroupServer) }},
		{"missing date", func(r *events.Receipt) { r.Timestamp = time.Time{} }},
		{"missing IDs", func(r *events.Receipt) { r.MessageIDs = []string{""} }},
	} {
		t.Run(test.name, func(t *testing.T) {
			evt := events.Receipt{
				MessageSource: types.MessageSource{Chat: peer, Sender: peer},
				MessageIDs:    []types.MessageID{"m1"},
				Timestamp:     time.Unix(1_800_000_100, 0), Type: types.ReceiptTypeRead,
			}
			test.change(&evt)
			if read := normalizeOutgoingRead(&evt, nil); read != nil {
				t.Fatalf("unexpected read confirmation: %+v", read)
			}
		})
	}
}

func TestHistoricalOutgoingReadEmitsTimestampWithOriginalMessage(t *testing.T) {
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
	var emitted []core.Event
	inbox := newInbox(ctx, whatsmeow.NewClient(device, nil), db.LIDMap, func(event core.Event) {
		emitted = append(emitted, event)
	})
	lid := "12345@lid"
	phone := "39000000000@s.whatsapp.net"
	owner := "67890@lid"
	const sentAt int64 = 1_800_000_000
	const readAt = sentAt + 18
	wrap := func(id string, outgoing bool, receipts ...*waWeb.UserReceipt) *waHistorySync.HistorySyncMsg {
		return &waHistorySync.HistorySyncMsg{Message: &waWeb.WebMessageInfo{
			Key:     &waCommon.MessageKey{ID: proto.String(id), FromMe: proto.Bool(outgoing)},
			Message: &waE2E.Message{Conversation: proto.String("hello")}, MessageTimestamp: proto.Uint64(uint64(sentAt)),
			OriginalSelfAuthorUserJIDString: proto.String(owner), UserReceipt: receipts,
		}}
	}
	readReceipt := &waWeb.UserReceipt{UserJID: proto.String(lid), ReadTimestamp: proto.Int64(readAt)}
	statusOnly := wrap("status-only", true)
	statusOnly.Message.Status = waWeb.WebMessageInfo_READ.Enum()
	played := wrap("played", true)
	played.Message.Status = waWeb.WebMessageInfo_PLAYED.Enum()
	inbox.history(&waHistorySync.HistorySync{Conversations: []*waHistorySync.Conversation{{
		ID: proto.String(lid), PnJID: proto.String(phone),
		Messages: []*waHistorySync.HistorySyncMsg{
			wrap("read", true, readReceipt, &waWeb.UserReceipt{UserJID: proto.String(phone), ReadTimestamp: proto.Int64(readAt + 4)}, &waWeb.UserReceipt{UserJID: proto.String(owner), ReadTimestamp: proto.Int64(readAt - 5)}),
			statusOnly,
			wrap("incoming", false, readReceipt),
			wrap("delivery-only", true, &waWeb.UserReceipt{UserJID: proto.String(lid), ReceiptTimestamp: proto.Int64(readAt)}),
			wrap("invalid-date", true, &waWeb.UserReceipt{UserJID: proto.String(lid), ReadTimestamp: proto.Int64(sentAt - 1)}),
			played,
		},
	}}}, time.Unix(readAt+60, 0))
	if len(emitted) != 6 {
		t.Fatalf("unexpected event count: %d", len(emitted))
	}
	read := emitted[0].Read
	if emitted[0].Message == nil || emitted[0].Message.Time != sentAt || read == nil || read.ChatID != phone || read.ReadAt != readAt || !slices.Equal(read.MessageIDs, []string{"read"}) {
		t.Fatalf("unexpected historical read: %+v", read)
	}
	read = emitted[1].Read
	if read == nil || !slices.Equal(read.MessageIDs, []string{"status-only"}) || read.ReadAt != -1 {
		t.Fatalf("read status with withheld timestamp was not retained: %+v", read)
	}
	for _, event := range emitted[2:] {
		if event.Read != nil {
			t.Fatalf("unexpected read for %s: %+v", event.Message.ID, event.Read)
		}
	}
}

func TestHistoricalOutgoingReadIgnoresGroupsAndSelfChat(t *testing.T) {
	web := &waWeb.WebMessageInfo{Status: waWeb.WebMessageInfo_READ.Enum()}
	for _, chat := range []string{"111@g.us", "12345@lid"} {
		message := core.Message{ID: "m1", ChatID: chat, NativeChatID: chat, SenderID: "12345:4@lid", Outgoing: true}
		if read := historicalOutgoingRead(message, web, nil); read != nil {
			t.Fatalf("unexpected historical confirmation for %s: %+v", chat, read)
		}
	}
}
