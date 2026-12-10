package whatsapp

import (
	"context"
	"testing"
	"time"

	"chapp/core"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestReplyAuthorUsesNativeAddress(t *testing.T) {
	phone := types.NewJID("39000000000", types.DefaultUserServer)
	lid := types.NewJID("12345", types.HiddenUserServer)
	own := types.NewJID("67890", types.HiddenUserServer)
	group := types.NewJID("98765", types.GroupServer)
	for _, test := range []struct {
		name   string
		target core.Message
		chat   types.JID
		want   types.JID
	}{
		{"direct native", core.Message{SenderID: "12345:4@lid"}, phone, lid},
		{"direct legacy", core.Message{}, lid, lid},
		{"self legacy", core.Message{Outgoing: true}, lid, own},
		{"group sender", core.Message{SenderID: "12345:4@lid"}, group, lid},
		{"group missing sender", core.Message{}, group, types.EmptyJID},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := replyAuthor(test.target, test.chat, own); got != test.want {
				t.Fatalf("quoted author = %v, want %v", got, test.want)
			}
		})
	}
}

func TestReplyWirePayloadAndNormalization(t *testing.T) {
	quote := &core.Quote{ID: "source", SenderID: "12345:4@lid", Text: "source text"}
	payload := buildTextMessage("reply text", quote)
	quoted := payload.GetExtendedTextMessage().GetContextInfo()
	if quoted.GetStanzaID() != "source" || quoted.GetParticipant() != "12345@lid" || quoted.GetQuotedMessage().GetConversation() != "source text" || quoted.GetRemoteJID() != "" {
		t.Fatalf("incorrect same-chat quote: %+v", quoted)
	}
	chat := types.NewJID("98765", types.GroupServer)
	sender := types.NewJID("67890", types.HiddenUserServer)
	info := types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: sender, IsGroup: true}, ID: "reply", Timestamp: time.Unix(40, 0)}
	live := &events.Message{Info: info, Message: payload}
	history, err := (&whatsmeow.Client{}).ParseWebMessage(chat, &waWeb.WebMessageInfo{
		Key:     &waCommon.MessageKey{ID: proto.String("reply"), Participant: proto.String(sender.String())},
		Message: payload, MessageTimestamp: proto.Uint64(40),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range []*events.Message{live, history} {
		msg, ok := normalizeMessage(event, types.EmptyJID, nil)
		if !ok || msg.Text != "reply text" || msg.ReplyTo == nil || msg.ReplyTo.ID != "source" || msg.ReplyTo.SenderID != "12345@lid" || msg.ReplyTo.Text != "source text" {
			t.Fatalf("incorrect normalized reply: %+v", msg.ReplyTo)
		}
	}
	editEnvelope := (&whatsmeow.Client{}).BuildEdit(chat, "reply", buildTextMessage("edited reply", quote))
	editEvent := (&events.Message{Info: info, RawMessage: editEnvelope}).UnwrapRaw()
	msg, ok := normalizeMessage(editEvent, types.EmptyJID, nil)
	if !ok || !msg.Edited || msg.ID != "reply" || msg.Text != "edited reply" || msg.ReplyTo == nil || msg.ReplyTo.ID != "source" {
		t.Fatalf("edit lost the original reply context: %+v", msg)
	}
	quoted.QuotedMessage = nil
	if msg, ok := normalizeMessage(live, types.EmptyJID, nil); !ok || msg.ReplyTo == nil || msg.ReplyTo.ID != "source" || msg.ReplyTo.Text != "" {
		t.Fatalf("reply without a preview did not preserve the source ID: %+v", msg.ReplyTo)
	}
	quoted.RemoteJID = proto.String("other@g.us")
	if msg, ok := normalizeMessage(live, types.EmptyJID, nil); !ok || msg.ReplyTo != nil {
		t.Fatalf("cross-chat quote incorrectly used a local ID: %+v", msg.ReplyTo)
	}
}

func TestReplyRequiresSameChatAndFallbackEditRemainsText(t *testing.T) {
	p := New(t.TempDir())
	_, err := p.Send(context.Background(), "12345@lid", "reply", &core.Message{ID: "source", ChatID: "67890@lid"})
	if err == nil || err.Error() != "il messaggio citato non appartiene alla conversazione WhatsApp" {
		t.Fatalf("expected reply chat validation before attempting connection, got %v", err)
	}
	message := buildTextMessage("edited", &core.Quote{ID: "source", Text: "quote with unknown author"})
	if message.GetConversation() != "edited" {
		t.Fatalf("missing quote metadata prevented ordinary edit text: %+v", message)
	}
}
