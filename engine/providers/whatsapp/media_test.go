package whatsapp

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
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

func TestNormalizeMediaPreservesCaptionAndPrivateDownloadReference(t *testing.T) {
	const signedURL = "https://mmg.whatsapp.net/not-stored?token=hidden"
	native := &waE2E.ImageMessage{
		URL: proto.String(signedURL), DirectPath: proto.String("/v/photo?signature=signed"), Mimetype: proto.String("image/jpeg"),
		Caption: proto.String("a caption"), FileLength: proto.Uint64(100),
		MediaKey: bytes.Repeat([]byte{1}, 32), FileSHA256: bytes.Repeat([]byte{2}, 32), FileEncSHA256: bytes.Repeat([]byte{3}, 32),
	}
	chat := types.NewJID("12345", types.HiddenUserServer)
	evt := &events.Message{
		Info:    types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: chat}, ID: "media-id", Timestamp: time.Unix(100, 0)},
		Message: &waE2E.Message{ImageMessage: native},
	}
	message, ok := normalizeMessage(evt, types.EmptyJID, nil)
	if !ok || message.ID != "media-id" || message.Text != "a caption" || message.Media == nil || message.Media.Kind != "image" || message.Media.MIME != "image/jpeg" || message.Media.Size != 100 || len(message.Media.Ref) == 0 {
		t.Fatalf("media message was not normalized: %+v", message)
	}
	if bytes.Contains(message.Media.Ref, []byte(signedURL)) {
		t.Fatal("stored the absolute URL in the reference")
	}
	native.Caption = nil
	if message, ok := normalizeMessage(evt, types.EmptyJID, nil); !ok || message.Text != "" || message.Media == nil {
		t.Fatalf("uncaptioned media was dropped: %+v", message)
	}
	native.ViewOnce = proto.Bool(true)
	if _, ok := normalizeMessage(evt, types.EmptyJID, nil); ok {
		t.Fatal("saved native view-once media")
	}
	native.ViewOnce = nil
	evt.IsViewOnce = true
	if _, ok := normalizeMessage(evt, types.EmptyJID, nil); ok {
		t.Fatal("saved a view-once wrapper")
	}
	fromHistory, err := (&whatsmeow.Client{}).ParseWebMessage(chat, &waWeb.WebMessageInfo{
		Key: &waCommon.MessageKey{ID: proto.String("history-media")}, Message: evt.Message, MessageTimestamp: proto.Uint64(100),
	})
	if err != nil {
		t.Fatal(err)
	}
	if message, ok := normalizeMessage(fromHistory, types.EmptyJID, nil); !ok || message.ID != "history-media" || message.Media == nil || len(message.Media.Ref) == 0 {
		t.Fatalf("history lost the media reference: %+v", message)
	}
}

func TestUploadedMediaBuildsNativePayloadAndReply(t *testing.T) {
	quote := &waE2E.ContextInfo{StanzaID: proto.String("quoted-id")}
	up := whatsmeow.UploadResponse{URL: "https://mmg.whatsapp.net/photo", DirectPath: "/v/photo?token=signed", FileLength: 3,
		MediaKey: bytes.Repeat([]byte{1}, 32), FileSHA256: bytes.Repeat([]byte{2}, 32), FileEncSHA256: bytes.Repeat([]byte{3}, 32), StreamingSidecar: []byte{4}}
	for _, kind := range []string{"image", "video", "audio", "document"} {
		t.Run(kind, func(t *testing.T) {
			media := core.Media{Kind: kind, Name: "file.bin", MIME: "application/octet-stream", Size: 3}
			payload := buildUploadedMedia(media, up, "caption", quote, true)
			attachment := mediaAttachment(payload)
			if attachment.media == nil || attachment.kind != kind || attachment.media.GetFileLength() != 3 || attachment.media.GetContextInfo().GetStanzaID() != "quoted-id" || !bytes.Equal(attachment.media.GetMediaKey(), up.MediaKey) {
				t.Fatalf("incorrect %s attachment", kind)
			}
			if kind == "video" && !bytes.Equal(payload.GetVideoMessage().GetStreamingSidecar(), up.StreamingSidecar) {
				t.Fatal("dropped the video integrity sidecar")
			}
			if kind == "audio" && !payload.GetAudioMessage().GetPTT() {
				t.Fatal("dropped push-to-talk")
			}
		})
	}
}

func TestMediaDirectPathRejectsAbsoluteAndAmbiguousURLs(t *testing.T) {
	for _, invalid := range []string{"https://localhost/a?a=b", "//localhost/a?a=b", "/v/a#fragment", "/v/a\\b?c=d", "/v/\nx", ""} {
		if validMediaPath(invalid) {
			t.Errorf("unexpectedly accepted direct path %q", invalid)
		}
	}
	if !validMediaPath("/v/media?token=signed") {
		t.Fatal("rejected a valid direct path")
	}
}

func TestMediaUploadChoosesNativeVoiceAndPreservesGIFAndAudioCaptions(t *testing.T) {
	voiceBytes := []byte("OggS\x00\x00\x00\x00OpusHead")
	voice := core.Media{Kind: "audio", Name: "../voice.ogg", MIME: "audio/ogg"}
	media, ptt, err := prepareMediaUpload(voice, voiceBytes, "")
	if err != nil || !ptt || media.Kind != "audio" || media.Name != "voice.ogg" {
		t.Fatalf("incorrect voice metadata: %+v, %v, %v", media, ptt, err)
	}
	media, ptt, err = prepareMediaUpload(voice, voiceBytes, "caption")
	if err != nil || ptt || media.Kind != "document" || !strings.HasPrefix(media.MIME, "audio/ogg") {
		t.Fatalf("audio with caption was not preserved as a document: %+v, %v, %v", media, ptt, err)
	}
	media, _, err = prepareMediaUpload(core.Media{Kind: "image", Name: "animation.gif", MIME: "image/jpeg"}, []byte("GIF89a"), "caption")
	if err != nil || media.Kind != "document" || media.MIME != "image/gif" {
		t.Fatalf("raw GIF was not identified and preserved: %+v, %v", media, err)
	}
}

func TestTelegramStickerUsesWhatsAppDocumentPayload(t *testing.T) {
	data := []byte{0x1f, 0x8b, 0x08, 0x00}
	media := core.Media{Kind: "document", Name: "wave.tgs", MIME: core.TelegramStickerMIME}
	media, ptt, err := prepareMediaUpload(media, data, "caption")
	if err != nil || ptt || nativeMediaType(media.Kind) != whatsmeow.MediaDocument {
		t.Fatalf("TGS upload used the wrong media type: %+v, %v, %v", media, ptt, err)
	}
	message := buildUploadedMedia(media, whatsmeow.UploadResponse{FileLength: uint64(len(data))}, "caption", nil, ptt)
	doc := message.GetDocumentMessage()
	if doc == nil || doc.GetMimetype() != core.TelegramStickerMIME || doc.GetFileName() != "wave.tgs" || doc.GetCaption() != "caption" {
		t.Fatalf("TGS upload did not preserve the document: %+v", doc)
	}
}

func TestQuoteMediaDoesNotCopyDownloadCredentials(t *testing.T) {
	media := core.Media{Kind: "document", Name: "report.pdf", MIME: "application/pdf", Ref: []byte("private-reference")}
	quote := quoteSnapshot(core.Message{Media: &media}).GetDocumentMessage()
	if quote == nil || quote.GetFileName() != "report.pdf" || quote.GetMimetype() != "application/pdf" || quote.GetDirectPath() != "" || len(quote.GetMediaKey()) != 0 {
		t.Fatal("document quote omitted metadata or copied its private download credentials")
	}
}

func TestMediaTransportRejectsOtherHostsAndBoundsChunkedAttachments(t *testing.T) {
	var calls int
	transport := mediaTransport{base: avatarTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: http.StatusOK, ContentLength: -1, Body: io.NopCloser(strings.NewReader("123456"))}, nil
	})}
	ctx := context.WithValue(context.Background(), mediaLimitKey{}, int64(4))
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://localhost/private", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := transport.RoundTrip(request); err == nil || calls != 0 {
		t.Fatal("unexpected private request reached transport")
	}
	request, err = http.NewRequestWithContext(ctx, http.MethodGet, "https://mmg.whatsapp.net/v/file", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := transport.RoundTrip(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if _, err := io.ReadAll(response.Body); !errors.Is(err, errMediaTooLarge) {
		t.Fatalf("oversized response was not rejected: %v", err)
	}
}
