package whatsapp

import (
	"testing"
	"time"

	"chapp/core"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestRecoverMissingSticker(t *testing.T) {
	phone := types.NewJID("111", types.DefaultUserServer)
	lid := types.NewJID("222", types.HiddenUserServer)
	request := stickerRequest{requestID: "req", messageID: "missing", chat: phone, native: lid}
	for _, chat := range []types.JID{phone, lid} {
		makeEvent := func() *events.Message {
			t.Helper()
			evt, err := (&whatsmeow.Client{}).ParseWebMessage(types.EmptyJID, &waWeb.WebMessageInfo{
				Key:     &waCommon.MessageKey{ID: proto.String("missing"), RemoteJID: proto.String(chat.String())},
				Message: &waE2E.Message{StickerMessage: testSticker()}, MessageTimestamp: proto.Uint64(uint64(time.Now().Unix())),
			})
			if err != nil {
				t.Fatal(err)
			}
			evt.UnavailableRequestID = "req"
			return evt
		}
		if !request.matches(makeEvent()) {
			t.Fatal("valid sticker rejected")
		}
		for name, change := range map[string]func(*events.Message){
			"live":          func(e *events.Message) { e.UnavailableRequestID = "" },
			"other request": func(e *events.Message) { e.UnavailableRequestID = "other" },
			"other ID":      func(e *events.Message) { e.Info.ID = "other" },
			"other chat":    func(e *events.Message) { e.Info.Chat = types.NewJID("333", types.HiddenUserServer) },
			"other sender":  func(e *events.Message) { e.Info.Sender = types.NewJID("333", types.DefaultUserServer) },
			"outgoing":      func(e *events.Message) { e.Info.IsFromMe = true },
			"absent time":   func(e *events.Message) { e.SourceWebMsg.MessageTimestamp = nil },
			"private":       func(e *events.Message) { e.IsViewOnce = true },
			"ephemeral":     func(e *events.Message) { e.IsEphemeral = true },
			"text":          func(e *events.Message) { e.Message = &waE2E.Message{Conversation: proto.String("hello")} },
		} {
			evt := makeEvent()
			change(evt)
			if request.matches(evt) {
				t.Errorf("accepted %s", name)
			}
		}
	}
}

func TestRecoveryDeliversHistoryOnce(t *testing.T) {
	phone := types.NewJID("111", types.DefaultUserServer)
	lid := types.NewJID("222", types.HiddenUserServer)
	client := whatsmeow.NewClient(&store.Device{}, nil)
	s := &session{client: client}
	r := &stickerRequest{requestID: "req", messageID: "missing", chat: phone, native: lid, done: make(chan error, 1)}
	s.recovery.Store(r)
	evt, err := client.ParseWebMessage(lid, &waWeb.WebMessageInfo{
		Key:     &waCommon.MessageKey{ID: proto.String(r.messageID)},
		Message: &waE2E.Message{StickerMessage: testSticker()}, MessageTimestamp: proto.Uint64(100),
	})
	if err != nil {
		t.Fatal(err)
	}
	var delivered []core.Event
	in := newInbox(t.Context(), client, nil, func(e core.Event) { delivered = append(delivered, e) })
	if s.handleRecovery(evt, in) {
		t.Fatal("swallowed an ordinary live sticker")
	}
	evt.UnavailableRequestID = r.requestID
	for range 2 {
		if !s.handleRecovery(evt, in) {
			t.Fatal("replayed sticker escaped to live inbox")
		}
	}
	if len(delivered) != 1 || !delivered[0].History || delivered[0].Typing != nil ||
		delivered[0].Message.ChatID != phone.String() || delivered[0].Message.Media.Kind != "sticker" {
		t.Fatalf("unexpected recovery events: %+v", delivered)
	}
	select {
	case err := <-r.done:
		if err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatal("no completion")
	}
}
