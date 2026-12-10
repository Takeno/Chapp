package whatsapp

import (
	"bytes"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

func TestUnsupportedWhatsAppMessageNormalizesLiveAndHistory(t *testing.T) {
	chat := types.NewJID("12345", types.DefaultUserServer)
	context := &waE2E.ContextInfo{
		StanzaID: proto.String("parent-id"),
		QuotedMessage: &waE2E.Message{ViewOnceMessage: &waE2E.FutureProofMessage{
			Message: &waE2E.Message{Conversation: proto.String("private quote")},
		}},
	}
	content := &waE2E.Message{
		ContactMessage:     &waE2E.ContactMessage{DisplayName: proto.String("Example Contact"), ContextInfo: context},
		MessageContextInfo: &waE2E.MessageContextInfo{MessageSecret: []byte("message secret")},
	}
	// A contact can have native fields introduced after this version of the decoder.
	futureField := protowire.AppendString(protowire.AppendTag(nil, 190, protowire.BytesType), "unknown contact data")
	content.ContactMessage.ProtoReflect().SetUnknown(futureField)
	wrapped := &waE2E.Message{DeviceSentMessage: &waE2E.DeviceSentMessage{Message: content}}
	live := (&events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: chat, Sender: chat}, ID: "native-id",
			PushName: "Sender", Timestamp: time.Unix(100, 0),
		},
		RawMessage: wrapped,
	}).UnwrapRaw()
	history, err := (&whatsmeow.Client{}).ParseWebMessage(chat, &waWeb.WebMessageInfo{
		Key: &waCommon.MessageKey{ID: proto.String("native-id")}, Message: wrapped,
		PushName: proto.String("Sender"), MessageTimestamp: proto.Uint64(100),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range []*events.Message{live, history} {
		message, ok := normalizeMessage(event, types.EmptyJID, nil)
		if !ok || message.ID != "native-id" || message.ChatID != chat.String() || message.NativeChatID != chat.String() ||
			message.Sender != "Sender" || message.SenderID != chat.String() || message.Time != 100 || message.Outgoing ||
			message.Text != "" || message.Media != nil || message.Unsupported == nil || message.Unsupported.Kind != "contactMessage" ||
			message.ReplyTo == nil || message.ReplyTo.ID != "parent-id" || message.ReplyTo.Text != "" {
			t.Fatalf("unexpected unsupported message: %+v", message)
		}
		var payload waE2E.Message
		if err := proto.Unmarshal(message.Unsupported.Payload, &payload); err != nil || payload.GetContactMessage().GetDisplayName() != "Example Contact" ||
			payload.GetDeviceSentMessage() != nil || payload.GetMessageContextInfo() != nil || payload.GetContactMessage().GetContextInfo() != nil ||
			!bytes.Equal(payload.GetContactMessage().ProtoReflect().GetUnknown(), futureField) {
			t.Fatalf("unexpected diagnostic payload: %v", err)
		}
	}
	if content.GetContactMessage().GetContextInfo() != context || content.GetMessageContextInfo() == nil {
		t.Fatal("normalization modified the native SDK content")
	}
}

func TestUnsupportedWhatsAppMessageSkipsControlsAndPrivateContent(t *testing.T) {
	chat := types.NewJID("12345", types.DefaultUserServer)
	info := types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: chat}, ID: "native-id", Timestamp: time.Unix(100, 0)}
	location := &waE2E.Message{LocationMessage: &waE2E.LocationMessage{DegreesLatitude: proto.Float64(42)}}
	for _, test := range []struct {
		name  string
		event events.Message
	}{
		{"empty envelope", events.Message{Message: &waE2E.Message{}}},
		{"empty payload", events.Message{Message: &waE2E.Message{LocationMessage: &waE2E.LocationMessage{}}}},
		{"keys", events.Message{Message: &waE2E.Message{SenderKeyDistributionMessage: &waE2E.SenderKeyDistributionMessage{GroupID: proto.String("group")}}}},
		{"poll update", events.Message{Message: &waE2E.Message{PollUpdateMessage: &waE2E.PollUpdateMessage{PollCreationMessageKey: &waCommon.MessageKey{ID: proto.String("poll")}}}}},
		{"ciphertext stub", events.Message{Message: location, SourceWebMsg: &waWeb.WebMessageInfo{MessageStubType: waWeb.WebMessageInfo_CIPHERTEXT.Enum()}}},
		{"ephemeral history", events.Message{Message: location, SourceWebMsg: &waWeb.WebMessageInfo{EphemeralDuration: proto.Uint32(60)}}},
		{"ephemeral wrapper", *(&events.Message{RawMessage: &waE2E.Message{EphemeralMessage: &waE2E.FutureProofMessage{Message: location}}}).UnwrapRaw()},
		{"view-once wrapper", *(&events.Message{RawMessage: &waE2E.Message{ViewOnceMessageV2: &waE2E.FutureProofMessage{Message: location}}}).UnwrapRaw()},
		{"disappearing location", events.Message{Message: &waE2E.Message{LocationMessage: &waE2E.LocationMessage{DegreesLatitude: proto.Float64(42), ContextInfo: &waE2E.ContextInfo{Expiration: proto.Uint32(60)}}}}},
		{"restricted sharing", events.Message{Message: &waE2E.Message{LocationMessage: location.LocationMessage, MessageContextInfo: &waE2E.MessageContextInfo{LimitSharing: &waCommon.LimitSharing{SharingLimited: proto.Bool(true)}}}}},
		{"unsupported edit", events.Message{Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(), Key: &waCommon.MessageKey{ID: proto.String("original")}, EditedMessage: location}}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			test.event.Info = info
			if message, ok := normalizeMessage(&test.event, types.EmptyJID, nil); ok {
				t.Fatalf("unexpected message: %+v", message)
			}
		})
	}
}

func TestUnsupportedWhatsAppMessageRetainsUnknownProtobufContent(t *testing.T) {
	wire := protowire.AppendString(protowire.AppendTag(nil, 190, protowire.BytesType), "future message")
	native := &waE2E.Message{}
	if err := proto.Unmarshal(wire, native); err != nil {
		t.Fatal(err)
	}
	native.SenderKeyDistributionMessage = &waE2E.SenderKeyDistributionMessage{GroupID: proto.String("sender key container")}
	native.FastRatchetKeySenderKeyDistributionMessage = &waE2E.SenderKeyDistributionMessage{GroupID: proto.String("fast-ratchet key container")}
	chat := types.NewJID("12345", types.DefaultUserServer)
	event := &events.Message{
		Info:    types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: chat}, ID: "native-id", Timestamp: time.Unix(100, 0)},
		Message: native,
	}
	message, ok := normalizeMessage(event, types.EmptyJID, nil)
	if !ok || message.Unsupported == nil || message.Unsupported.Kind != "unknownMessage" || !bytes.Equal(message.Unsupported.Payload, wire) {
		t.Fatalf("unknown native content was lost: %+v", message)
	}
}

func TestUnsupportedWhatsAppUnrecognizedAudioSticker(t *testing.T) {
	chat := types.NewJID("12345", types.DefaultUserServer)
	event := &events.Message{
		Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: chat}, ID: "native-id", Timestamp: time.Unix(100, 0)},
		Message: &waE2E.Message{AudioStickerMessage: &waE2E.FutureProofMessage{
			Message: &waE2E.Message{AudioMessage: &waE2E.AudioMessage{Mimetype: proto.String("audio/ogg")}},
		}},
	}
	message, ok := normalizeMessage(event, types.EmptyJID, nil)
	if !ok || message.Unsupported == nil || message.Unsupported.Kind != "audioStickerMessage" || len(message.Unsupported.Payload) == 0 {
		t.Fatalf("audio sticker wrapper was lost: %+v", message)
	}
	event.Message.AudioStickerMessage.Message.AudioMessage.ViewOnce = proto.Bool(true)
	if message, ok := normalizeMessage(event, types.EmptyJID, nil); ok {
		t.Fatalf("private nested audio sticker was captured: %+v", message)
	}
}
