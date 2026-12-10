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
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestReactionPayloadUsesOriginalMessageKey(t *testing.T) {
	self := types.NewJID("39000000000", types.DefaultUserServer)
	client := whatsmeow.NewClient(&store.Device{ID: &self}, nil)
	for _, test := range []struct {
		name, chat, nativeChat, sender, emoji, participant string
		mine                                               bool
	}{
		{"own direct", "123@s.whatsapp.net", "321@lid", self.String(), "👍", "", true},
		{"incoming direct", "123@s.whatsapp.net", "321@lid", "321@lid", "👍", "", false},
		{"incoming group removal", "456@g.us", "456@g.us", "789:3@lid", "", "789@lid", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			original := core.Message{ID: "message", ChatID: test.chat, NativeChatID: test.nativeChat, SenderID: test.sender, Outgoing: test.mine, Media: &core.Media{Kind: "image"}}
			chat, err := validateReaction(original, test.emoji)
			if err != nil {
				t.Fatal(err)
			}
			message := buildReaction(client, original, chat, test.emoji).GetReactionMessage()
			key := message.GetKey()
			if key.GetRemoteJID() != test.nativeChat || key.GetID() != original.ID || key.GetParticipant() != test.participant || key.GetFromMe() != test.mine || message.GetText() != test.emoji || message.GetSenderTimestampMS() <= 0 {
				t.Fatalf("unexpected reaction payload: %v", message)
			}
			confirmed, err := confirmedReaction(whatsmeow.SendResponse{Timestamp: time.Now()}, original, message)
			if err != nil || confirmed == nil || !confirmed.Mine || confirmed.ChatID != test.chat || confirmed.MessageID != original.ID || confirmed.Emoji != test.emoji || confirmed.TimestampMS != message.GetSenderTimestampMS() {
				t.Fatalf("unexpected confirmation: %+v, %v", confirmed, err)
			}
			if update, err := confirmedReaction(whatsmeow.SendResponse{}, original, message); err == nil || update != nil {
				t.Fatalf("accepted unconfirmed reaction: %+v, %v", update, err)
			}
		})
	}
}

func TestReactionRejectsInvalidOrDisconnectedTargets(t *testing.T) {
	for _, message := range []core.Message{
		{ChatID: "123@s.whatsapp.net"},
		{ID: "message", ChatID: "123@broadcast"},
		{ID: "message", ChatID: "123@g.us", NativeChatID: "456@g.us", Outgoing: true},
		{ID: "message", ChatID: "123@g.us", SenderID: "456@g.us"},
	} {
		if _, err := validateReaction(message, "👍"); err == nil {
			t.Fatalf("accepted invalid reaction target: %+v", message)
		}
	}
	if update, err := New(t.TempDir()).SetReaction(context.Background(), core.Message{ID: "message", ChatID: "123@s.whatsapp.net"}, "👍"); err == nil || update != nil {
		t.Fatalf("accepted disconnected reaction: %+v, %v", update, err)
	}
}

func TestInboxReceivesLiveReactionWithoutMessageOrChatEvent(t *testing.T) {
	ctx := context.Background()
	db, err := openStore(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	self := types.NewJID("39000000000", types.DefaultUserServer)
	device := &store.Device{ID: &self}
	peer := types.NewJID("39000000001", types.DefaultUserServer)
	lid := types.NewJID("321", types.HiddenUserServer)
	group := types.NewJID("456", types.GroupServer)
	stamp := time.Unix(1_800_000_000, 0)
	var emitted []core.Event
	inbox := newInbox(ctx, whatsmeow.NewClient(device, nil), db.LIDMap, func(event core.Event) { emitted = append(emitted, event) })
	emit := func(source types.MessageSource, remote, id, emoji string, at int64, fromMe bool) {
		message := &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{
			Key:  &waCommon.MessageKey{RemoteJID: proto.String(remote), ID: proto.String(id), FromMe: proto.Bool(fromMe)},
			Text: proto.String(emoji), SenderTimestampMS: proto.Int64(at),
		}}
		inbox.receive(&events.Message{Info: types.MessageInfo{MessageSource: source, ID: "transport", Timestamp: stamp}, Message: message}, false, "Do not create a chat", types.EmptyJID)
	}
	groupSource := types.MessageSource{Chat: group, Sender: lid, SenderAlt: peer, IsGroup: true}
	// The key's FromMe describes the author of the target relative to the reactor.
	emit(groupSource, group.String(), "message", "👍", stamp.UnixMilli()+123, true)
	emit(types.MessageSource{Chat: group, Sender: peer, IsGroup: true}, group.String(), "message", "", stamp.UnixMilli()+124, false)
	// In a direct incoming reaction, the key can use the actor's recipient JID.
	emit(types.MessageSource{Chat: lid, Sender: lid, SenderAlt: peer}, self.String(), "ours", "❤️", stamp.UnixMilli()+125, false)
	emit(types.MessageSource{Chat: lid, Sender: self, IsFromMe: true, RecipientAlt: peer}, lid.String(), "theirs", "😂", stamp.UnixMilli()+126, false)
	emit(groupSource, "999@g.us", "message", "👍", stamp.UnixMilli()+127, false)
	emit(groupSource, group.String(), "", "👍", stamp.UnixMilli()+128, false)
	want := []core.ReactionUpdate{
		{ChatID: group.String(), MessageID: "message", ActorID: peer.String(), ActorAlias: lid.String(), Emoji: "👍", TimestampMS: stamp.UnixMilli() + 123},
		{ChatID: group.String(), MessageID: "message", ActorID: peer.String(), ActorAlias: lid.String(), TimestampMS: stamp.UnixMilli() + 124},
		{ChatID: peer.String(), MessageID: "ours", ActorID: peer.String(), Emoji: "❤️", TimestampMS: stamp.UnixMilli() + 125},
		{ChatID: peer.String(), MessageID: "theirs", Mine: true, Emoji: "😂", TimestampMS: stamp.UnixMilli() + 126},
	}
	if len(emitted) != len(want) {
		t.Fatalf("got %d events, want %d", len(emitted), len(want))
	}
	for index, event := range emitted {
		if event.Chat != nil || event.Message != nil || event.History || event.Typing != nil || len(event.Reactions) != 1 {
			t.Fatalf("unexpected event: %+v", event)
		}
		got, expected := event.Reactions[0], want[index]
		if got.ChatID != expected.ChatID || got.MessageID != expected.MessageID || got.ActorID != expected.ActorID || got.ActorAlias != expected.ActorAlias || got.Mine != expected.Mine || got.Emoji != expected.Emoji || got.TimestampMS != expected.TimestampMS {
			t.Fatalf("got reaction %+v, want %+v", got, expected)
		}
	}
}

func TestInboxReceivesEncryptedGroupReaction(t *testing.T) {
	ctx := context.Background()
	db, err := openStore(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	self := types.NewJID("39000000000", types.DefaultUserServer)
	lid := types.NewJID("321", types.HiddenUserServer)
	group := types.NewJID("456", types.GroupServer)
	sender := types.NewJID("789", types.HiddenUserServer)
	device := &store.Device{ID: &self, LID: lid, MsgSecrets: reactionSecretStore{sender: sender}}
	client := whatsmeow.NewClient(device, nil)
	info := &types.MessageInfo{MessageSource: types.MessageSource{Chat: group, Sender: sender, IsGroup: true}, ID: "message"}
	clear := client.BuildReaction(group, sender, info.ID, "👍").GetReactionMessage()
	clear.SenderTimestampMS = proto.Int64(1_800_000_000_123)
	encrypted, err := client.EncryptReaction(ctx, info, clear)
	if err != nil {
		t.Fatal(err)
	}
	var emitted []core.Event
	inbox := newInbox(ctx, client, db.LIDMap, func(event core.Event) { emitted = append(emitted, event) })
	inbox.receive(&events.Message{
		Info:    types.MessageInfo{MessageSource: types.MessageSource{Chat: group, Sender: lid, IsFromMe: true, IsGroup: true}, ID: "envelope"},
		Message: &waE2E.Message{EncReactionMessage: encrypted},
	}, false, "", types.EmptyJID)
	if len(emitted) != 1 || emitted[0].Message != nil || len(emitted[0].Reactions) != 1 {
		t.Fatalf("unexpected encrypted reaction event: %+v", emitted)
	}
	update := emitted[0].Reactions[0]
	if update.ChatID != group.String() || update.MessageID != info.ID || update.Emoji != "👍" || !update.Mine || update.TimestampMS != clear.GetSenderTimestampMS() {
		t.Fatalf("unexpected decrypted reaction: %+v", update)
	}
}

type reactionSecretStore struct {
	store.MsgSecretStore
	sender types.JID
}

func (s reactionSecretStore) GetMessageSecret(context.Context, types.JID, types.JID, types.MessageID) ([]byte, types.JID, error) {
	return make([]byte, 32), s.sender, nil
}

func TestHistoryReactionsFollowTargetsAndPreserveActors(t *testing.T) {
	ctx := context.Background()
	db, err := openStore(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	self := types.NewJID("39000000000", types.DefaultUserServer)
	peer := types.NewJID("39000000001", types.DefaultUserServer)
	lid := types.NewJID("321", types.HiddenUserServer)
	group := types.NewJID("456", types.GroupServer)
	client := whatsmeow.NewClient(&store.Device{ID: &self}, nil)
	now := time.Unix(1_800_000_000, 0)
	var emitted []core.Event
	inbox := newInbox(ctx, client, db.LIDMap, func(event core.Event) { emitted = append(emitted, event) })
	backfill := func(id string, at time.Time, content *waE2E.Message, reactions ...*waWeb.Reaction) *waHistorySync.HistorySyncMsg {
		return &waHistorySync.HistorySyncMsg{Message: &waWeb.WebMessageInfo{
			Key:     &waCommon.MessageKey{ID: proto.String(id), Participant: proto.String(lid.String())},
			Message: content, MessageTimestamp: proto.Uint64(uint64(at.Unix())), Reactions: reactions,
		}}
	}
	removal := &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{
		Key:  &waCommon.MessageKey{ID: proto.String("target"), RemoteJID: proto.String(group.String())},
		Text: proto.String(""), SenderTimestampMS: proto.Int64(now.UnixMilli() + 3),
	}}
	inbox.history(&waHistorySync.HistorySync{PhoneNumberToLidMappings: []*waHistorySync.PhoneNumberToLIDMapping{{PnJID: proto.String(peer.String()), LidJID: proto.String(lid.String())}}, Conversations: []*waHistorySync.Conversation{{
		ID: proto.String(group.String()), Messages: []*waHistorySync.HistorySyncMsg{
			backfill("reaction-envelope", now, removal),
			backfill("target", now.Add(-time.Hour), &waE2E.Message{Conversation: proto.String("original")},
				&waWeb.Reaction{Key: &waCommon.MessageKey{ID: proto.String("peer-envelope"), Participant: proto.String(lid.String()), RemoteJID: proto.String(group.String())}, Text: proto.String("👍"), SenderTimestampMS: proto.Int64(now.UnixMilli() + 1)},
				&waWeb.Reaction{Key: &waCommon.MessageKey{ID: proto.String("own-envelope"), FromMe: proto.Bool(true)}, Text: proto.String("❤️"), SenderTimestampMS: proto.Int64(now.UnixMilli() + 2)},
			),
		},
	}}}, now)
	if len(emitted) != 2 || emitted[0].Message == nil || emitted[0].Message.ID != "target" || len(emitted[0].Reactions) != 2 || !emitted[0].History {
		t.Fatalf("unexpected history events: %+v", emitted)
	}
	attached := emitted[0].Reactions
	if attached[0].ActorID != peer.String() || attached[0].ActorAlias != lid.String() || attached[0].Mine || attached[0].MessageID != "target" || attached[0].Emoji != "👍" || !attached[1].Mine || attached[1].MessageID != "target" || attached[1].Emoji != "❤️" {
		t.Fatalf("unexpected attached reactions: %+v", attached)
	}
	update := emitted[1]
	if update.Message != nil || update.Chat != nil || !update.History || len(update.Reactions) != 1 || update.Reactions[0].ActorID != peer.String() || update.Reactions[0].Emoji != "" || update.Reactions[0].MessageID != "target" {
		t.Fatalf("unexpected backfilled removal: %+v", update)
	}
}
