package whatsapp

import (
	"bytes"
	"testing"
	"time"

	"chapp/core"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func testSticker() *waE2E.StickerMessage {
	return &waE2E.StickerMessage{
		DirectPath:    proto.String("/v/sticker?token=signed"),
		MediaKey:      bytes.Repeat([]byte{1}, 32),
		FileSHA256:    bytes.Repeat([]byte{2}, 32),
		FileEncSHA256: bytes.Repeat([]byte{3}, 32),
	}
}

func TestNormalizeWhatsAppSticker(t *testing.T) {
	chat := types.NewJID("12345", types.DefaultUserServer)
	own := types.NewJID("67890", types.DefaultUserServer)
	info := types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: chat}, ID: "sticker-id", Timestamp: time.Unix(100, 0)}
	for _, tt := range []struct {
		name, mime, wantMIME, wantName string
		length                         uint64
		animated, lottie, wrapLottie   bool
	}{
		{"static", "", "image/webp", "sticker.webp", 0, false, false, false},
		{"animated WebP", "image/webp", "image/webp", "sticker.webp", 100, true, false, false},
		{"Lottie by MIME", "Application/WAS; charset=binary", "application/was", "sticker.was", 100, false, false, false},
		{"Lottie by flag", "", "application/was", "sticker.was", 0, false, true, false},
		{"Lottie by wrapper", "image/webp", "application/was", "sticker.was", 0, false, false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			sticker := testSticker()
			sticker.URL = proto.String("https://mmg.whatsapp.net/not-stored?token=hidden")
			if tt.length != 0 {
				sticker.FileLength = proto.Uint64(tt.length)
			}
			sticker.Mimetype = proto.String(tt.mime)
			sticker.IsAnimated = proto.Bool(tt.animated)
			sticker.IsLottie = proto.Bool(tt.lottie)
			sticker.ContextInfo = &waE2E.ContextInfo{
				StanzaID: proto.String("quoted-id"), Participant: proto.String(chat.String()),
				QuotedMessage: &waE2E.Message{Conversation: proto.String("quoted text")},
			}
			wire := &waE2E.Message{StickerMessage: sticker}
			if tt.wrapLottie {
				wire = &waE2E.Message{LottieStickerMessage: &waE2E.FutureProofMessage{Message: wire}}
			}
			outgoingInfo := info
			outgoingInfo.IsFromMe, outgoingInfo.Sender = true, own
			live := (&events.Message{Info: info, RawMessage: wire}).UnwrapRaw()
			device := (&events.Message{Info: outgoingInfo, RawMessage: &waE2E.Message{
				DeviceSentMessage: &waE2E.DeviceSentMessage{Message: wire},
			}}).UnwrapRaw()
			history, err := (&whatsmeow.Client{}).ParseWebMessage(chat, &waWeb.WebMessageInfo{
				Key: &waCommon.MessageKey{ID: proto.String(info.ID)}, Message: wire, MessageTimestamp: proto.Uint64(100),
			})
			if err != nil {
				t.Fatal(err)
			}
			ownHistory, err := (&whatsmeow.Client{}).ParseWebMessage(chat, &waWeb.WebMessageInfo{
				Key:     &waCommon.MessageKey{ID: proto.String(info.ID), FromMe: proto.Bool(true)},
				Message: wire, MessageTimestamp: proto.Uint64(100), OriginalSelfAuthorUserJIDString: proto.String(own.String()),
			})
			if err != nil {
				t.Fatal(err)
			}
			for _, event := range []*events.Message{live, device, history, ownHistory} {
				got, ok := normalizeMessage(event, types.EmptyJID, nil)
				if !ok || got.ID != info.ID || got.Outgoing != event.Info.IsFromMe || got.Text != "" ||
					got.Media == nil || got.Media.Kind != "sticker" || got.Media.MIME != tt.wantMIME ||
					got.Media.Name != tt.wantName || got.Media.Size != int64(tt.length) ||
					got.Media.Animated != (tt.animated || tt.wantMIME == "application/was") {
					t.Fatalf("incorrect normalized sticker: %+v, media=%+v", got, got.Media)
				}
				if ref := got.Media.Ref; len(ref) == 0 || bytes.Contains(ref, []byte(sticker.GetURL())) {
					t.Fatal("sticker lost its download reference or exposed its absolute URL")
				}
				if got.ReplyTo == nil || got.ReplyTo.ID != "quoted-id" || got.ReplyTo.Text != "quoted text" {
					t.Fatalf("sticker lost its quote: %+v", got.ReplyTo)
				}
			}
		})
	}
}

func TestWhatsAppStickerDownloadUsesNativeImageKeys(t *testing.T) {
	if got, want := nativeMediaType("sticker"), whatsmeow.GetMediaType(testSticker()); got == "" || got != want {
		t.Fatalf("sticker download media type = %q, want %q", got, want)
	}
	if _, _, err := prepareMediaUpload(core.Media{Kind: "sticker", MIME: "image/webp"}, []byte("sticker"), ""); err == nil {
		t.Fatal("sticker upload unexpectedly accepted without an upload payload")
	}
}

func TestWhatsAppStickerQuoteAndPrivacy(t *testing.T) {
	chat := types.NewJID("12345", types.DefaultUserServer)
	info := types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: chat}, ID: "message", Timestamp: time.Unix(100, 0)}
	sticker := testSticker()
	sticker.IsAnimated = proto.Bool(true)
	wire := &waE2E.Message{StickerMessage: sticker}
	for _, tt := range []struct {
		name, preview string
		wire          *waE2E.Message
	}{
		{"static", "Sticker", &waE2E.Message{StickerMessage: testSticker()}},
		{"animated", "Sticker animato", wire},
		{"Lottie by wrapper", "Sticker animato", &waE2E.Message{
			LottieStickerMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{StickerMessage: testSticker()}},
		}},
		{"ephemeral", "", &waE2E.Message{EphemeralMessage: &waE2E.FutureProofMessage{Message: wire}}},
		{"view once", "", &waE2E.Message{ViewOnceMessageV2: &waE2E.FutureProofMessage{Message: wire}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.preview == "" {
				event := (&events.Message{Info: info, RawMessage: tt.wire}).UnwrapRaw()
				if _, ok := normalizeMessage(event, types.EmptyJID, nil); ok {
					t.Fatal("retained a private sticker")
				}
			}
			reply := textWithContext("reply", &waE2E.ContextInfo{StanzaID: proto.String("source"), QuotedMessage: tt.wire})
			message, ok := normalizeMessage(&events.Message{Info: info, Message: reply}, types.EmptyJID, nil)
			if !ok || message.ReplyTo == nil || message.ReplyTo.ID != "source" || message.ReplyTo.Text != tt.preview {
				t.Fatalf("incorrect sticker quote preview: %+v", message.ReplyTo)
			}
		})
	}
	quoted := quoteSnapshot(core.Message{Media: &core.Media{Kind: "sticker", MIME: "image/webp", Ref: []byte("secret")}}).GetStickerMessage()
	if quoted == nil || quoted.GetMimetype() != "image/webp" || quoted.GetDirectPath() != "" ||
		len(quoted.GetMediaKey()) != 0 || len(quoted.GetFileSHA256()) != 0 || len(quoted.GetFileEncSHA256()) != 0 {
		t.Fatalf("incorrect sticker quote snapshot: %+v", quoted)
	}
	lottie := quoteSnapshot(core.Message{Media: &core.Media{Kind: "sticker", MIME: "application/was", Animated: true}}).GetStickerMessage()
	if lottie.GetMimetype() != "application/was" || !lottie.GetIsLottie() || !lottie.GetIsAnimated() {
		t.Fatalf("Lottie sticker quote lost its media type or animation flags: %+v", lottie)
	}

	photo := &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Mimetype: proto.String("image/webp")}}
	message, ok := normalizeMessage(&events.Message{Info: info, Message: photo}, types.EmptyJID, nil)
	if !ok || message.Media == nil || message.Media.Kind != "image" || message.Media.MIME != "image/webp" {
		t.Fatalf("mistook a WebP photo for a sticker: %+v", message.Media)
	}
}
