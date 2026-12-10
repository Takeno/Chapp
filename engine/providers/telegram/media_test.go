package telegram

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"fmt"
	"reflect"
	"testing"

	"chapp/core"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

func TestTelegramMediaNormalizesHistoryAndCaptionlessEdits(t *testing.T) {
	provider := rpcTestProvider(t, func(_ context.Context, input bin.Encoder, _ bin.Decoder) error {
		return fmt.Errorf("unexpected normalization RPC %T", input)
	})
	photo := &tg.MessageMediaPhoto{Photo: &tg.Photo{ID: 910, Sizes: []tg.PhotoSizeClass{
		&tg.PhotoSize{Type: "x", Size: 80},
		&tg.PhotoSizeProgressive{Type: "y", Sizes: []int{70, 120}},
		&tg.PhotoSize{Type: "w", Size: core.MaxMediaBytes + 1},
	}}}
	message := &tg.Message{ID: 12, PeerID: &tg.PeerUser{UserID: 42}, Media: photo, ReplyTo: &tg.MessageReplyHeader{ReplyToMsgID: 11}}
	event := provider.connection.messageEvent(t.Context(), tg.Entities{}, message, core.Event{History: true})
	if event.Message == nil || event.Message.Media == nil || event.Message.Text != "" || event.Message.ReplyTo.ID != "11" ||
		event.Message.Media.Kind != "image" || event.Message.Media.Size != 120 || !bytes.Equal(event.Message.Media.Ref, attachmentRef('p', 910)) {
		t.Fatalf("unexpected historical photo: %+v", event.Message)
	}
	message.SetEditDate(120)
	for _, test := range []struct {
		name, mime, kind string
		attribute        tg.DocumentAttributeClass
	}{
		{"clip.mp4", "video/mp4", "video", &tg.DocumentAttributeVideo{}},
		{"voice.ogg", "audio/ogg", "audio", &tg.DocumentAttributeAudio{Voice: true}},
		{"animation.gif", "image/gif", "image", &tg.DocumentAttributeAnimated{}},
		{"notes.pdf", "application/pdf", "document", &tg.DocumentAttributeFilename{FileName: "notes.pdf"}},
	} {
		message.Media = &tg.MessageMediaDocument{Document: &tg.Document{ID: 911, MimeType: test.mime, Size: 6, Attributes: []tg.DocumentAttributeClass{
			test.attribute, &tg.DocumentAttributeFilename{FileName: "../" + test.name},
		}}}
		event := provider.connection.messageEvent(t.Context(), tg.Entities{}, message, core.Event{EditOnly: true})
		if !event.EditOnly || event.Chat != nil || event.Message == nil || !event.Message.Edited || event.Message.Text != "" ||
			event.Message.Media == nil || event.Message.Media.Kind != test.kind || event.Message.Media.Name != test.name {
			t.Fatalf("unexpected attachment edit for %s: %+v", test.name, event.Message)
		}
	}
	for _, media := range []tg.MessageMediaClass{
		&tg.MessageMediaPhoto{Photo: photo.Photo, TTLSeconds: 30},
		&tg.MessageMediaDocument{Document: &tg.Document{ID: 1}, TTLSeconds: 2_147_483_647},
	} {
		message.Media, message.Message = media, "caption only"
		event := provider.connection.messageEvent(t.Context(), tg.Entities{}, message, core.Event{})
		if event.Message == nil || event.Message.Media != nil || event.Message.Text != "caption only" {
			t.Fatalf("ephemeral attachment was exposed: %+v", event.Message)
		}
	}
}

func TestTelegramStickerNormalizesHistory(t *testing.T) {
	provider := rpcTestProvider(t, func(_ context.Context, input bin.Encoder, _ bin.Decoder) error {
		return fmt.Errorf("unexpected normalization RPC %T", input)
	})
	for _, test := range []struct {
		mime, name, wantName, wantMIME string
		sticker                        bool
	}{
		{"application/x-tgsticker", "", "sticker.tgs", "application/x-tgsticker", true},
		{"application/x-gzip", "", "sticker.tgs", "application/x-tgsticker", true},
		{"application/octet-stream", "../wave.tgs", "wave.tgs", "application/x-tgsticker", true},
		{"application/octet-stream", "../file.tgs", "file.tgs", "application/octet-stream", false},
	} {
		attrs := []tg.DocumentAttributeClass{&tg.DocumentAttributeFilename{FileName: test.name}}
		if test.sticker {
			attrs = append(attrs, &tg.DocumentAttributeSticker{Alt: "👋", Stickerset: &tg.InputStickerSetEmpty{}})
		}
		message := &tg.Message{ID: 12, PeerID: &tg.PeerUser{UserID: 42}, ReplyTo: &tg.MessageReplyHeader{ReplyToMsgID: 11},
			Media: &tg.MessageMediaDocument{Document: &tg.Document{ID: 911, MimeType: test.mime, Size: 100, Attributes: attrs}}}
		event := provider.connection.messageEvent(t.Context(), tg.Entities{}, message, core.Event{History: true})
		if event.Message == nil || event.Message.Text != "" || event.Message.ReplyTo == nil || event.Message.ReplyTo.ID != "11" || !event.History {
			t.Fatalf("unexpected historical message %+v", event.Message)
		}
		got := event.Message.Media
		if got == nil || got.Kind != "document" || got.Name != test.wantName || got.MIME != test.wantMIME ||
			got.Size != 100 || !bytes.Equal(got.Ref, attachmentRef('d', 911)) {
			t.Fatalf("unexpected sticker metadata %+v", got)
		}
	}
}

func TestTelegramMediaDownloadRefreshesExpiredReferenceInExactChannel(t *testing.T) {
	var fetches, downloads int
	content := telegramStickerFixture(t)
	provider := rpcTestProvider(t, func(_ context.Context, input bin.Encoder, output bin.Decoder) error {
		switch request := input.(type) {
		case *tg.ChannelsGetMessagesRequest:
			if !reflect.DeepEqual(request.Channel, &tg.InputChannel{ChannelID: 42, AccessHash: 71}) ||
				!reflect.DeepEqual(request.ID, []tg.InputMessageClass{&tg.InputMessageID{ID: 19}}) {
				return fmt.Errorf("wrong attachment fetch route: %v", request)
			}
			fetches++
			output.(*tg.MessagesMessagesBox).Messages = &tg.MessagesChannelMessages{Messages: []tg.MessageClass{
				&tg.Message{PeerID: &tg.PeerChannel{ChannelID: 42}, ID: 19, Media: &tg.MessageMediaDocument{Document: &tg.Document{
					ID: 99, AccessHash: 80, FileReference: []byte{byte(fetches)}, MimeType: core.TelegramStickerMIME, Size: int64(len(content)),
				}}},
			}}
		case *tg.UploadGetFileRequest:
			downloads++
			loc, ok := request.Location.(*tg.InputDocumentFileLocation)
			if !ok || loc.ID != 99 || loc.AccessHash != 80 || !bytes.Equal(loc.FileReference, []byte{byte(downloads)}) {
				return fmt.Errorf("wrong download location: %v", request.Location)
			}
			if downloads == 1 {
				return tgerr.New(400, "FILE_REFERENCE_EXPIRED")
			}
			output.(*tg.UploadFileBox).File = &tg.UploadFile{Type: &tg.StorageFileUnknown{}, Bytes: content}
		default:
			return fmt.Errorf("unexpected RPC %T", request)
		}
		return nil
	})
	message := core.Message{ID: "19", ChatID: "channel:42", Media: &core.Media{Kind: "document", Ref: attachmentRef('d', 99)}}
	data, err := provider.DownloadMedia(t.Context(), message)
	if err != nil || !bytes.Equal(data, content) || fetches != 2 || downloads != 2 {
		t.Fatalf("download returned %q, with %d metadata fetches and %d file requests, error %v", data, fetches, downloads, err)
	}
}

func TestTelegramMediaDownloadRejectsForeignOrEphemeralMessage(t *testing.T) {
	for _, test := range []struct {
		name string
		peer int64
		ttl  int
	}{
		{"foreign", 43, 0}, {"ephemeral", 42, 60},
	} {
		t.Run(test.name, func(t *testing.T) {
			provider := rpcTestProvider(t, func(_ context.Context, input bin.Encoder, output bin.Decoder) error {
				if get, ok := input.(*tg.MessagesGetMessagesRequest); !ok || !reflect.DeepEqual(get.ID, []tg.InputMessageClass{&tg.InputMessageID{ID: 19}}) {
					t.Fatalf("unsafe download RPC: %v", input)
				}
				output.(*tg.MessagesMessagesBox).Messages = &tg.MessagesMessages{Messages: []tg.MessageClass{
					&tg.Message{PeerID: &tg.PeerUser{UserID: test.peer}, ID: 19, TTLPeriod: test.ttl,
						Media: &tg.MessageMediaDocument{Document: &tg.Document{ID: 99, MimeType: "application/pdf", Size: 6}}},
				}}
				return nil
			})
			message := core.Message{ID: "19", ChatID: "user:42", Media: &core.Media{Kind: "document", Ref: attachmentRef('d', 99)}}
			if data, err := provider.DownloadMedia(t.Context(), message); err == nil || data != nil {
				t.Fatalf("unsafe attachment returned %q with error %v", data, err)
			}
		})
	}
}

func TestTelegramSendMediaUploadsBytesWithCaptionAndReply(t *testing.T) {
	for _, test := range []struct {
		kind, name, mime string
		data             []byte
		mediaType        tg.InputMediaClass
		attribute        tg.DocumentAttributeClass
	}{
		{"image", "photo.png", "image/png", []byte("png fixture"), &tg.InputMediaUploadedPhoto{}, nil},
		{"image", "clip.gif", "image/gif", []byte("gif fixture"), &tg.InputMediaUploadedDocument{}, &tg.DocumentAttributeAnimated{}},
		{"video", "clip.mp4", "video/mp4", movieFixture(), &tg.InputMediaUploadedDocument{}, &tg.DocumentAttributeVideo{W: 640, H: 480, Duration: 2, SupportsStreaming: true}},
		{"audio", "voice.ogg", "audio/ogg", opusFixture(), &tg.InputMediaUploadedDocument{}, &tg.DocumentAttributeAudio{Voice: true, Duration: 1}},
		{"document", "notes.pdf", "application/pdf", []byte("pdf fixture"), &tg.InputMediaUploadedDocument{}, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			var parts, messages int
			provider := rpcTestProvider(t, func(_ context.Context, input bin.Encoder, output bin.Decoder) error {
				switch request := input.(type) {
				case *tg.UploadSaveFilePartRequest:
					parts++
					if !bytes.Equal(request.Bytes, test.data) {
						return fmt.Errorf("incorrect upload data")
					}
					output.(*tg.BoolBox).Bool = &tg.BoolTrue{}
				case *tg.MessagesSendMediaRequest:
					messages++
					if reflect.TypeOf(request.Media) != reflect.TypeOf(test.mediaType) || request.Message != "didascalia" ||
						!reflect.DeepEqual(request.Peer, &tg.InputPeerChat{ChatID: 42}) ||
						!reflect.DeepEqual(request.ReplyTo, &tg.InputReplyToMessage{ReplyToMsgID: 20}) {
						return fmt.Errorf("unexpected native upload request %v", request)
					}
					if doc, ok := request.Media.(*tg.InputMediaUploadedDocument); ok {
						if doc.MimeType != test.mime || doc.ForceFile != (test.kind == "document") ||
							!reflect.DeepEqual(doc.Attributes[0], &tg.DocumentAttributeFilename{FileName: test.name}) {
							return fmt.Errorf("wrong document attributes: %v", doc)
						}
						if test.attribute != nil && (len(doc.Attributes) != 2 || !reflect.DeepEqual(doc.Attributes[1], test.attribute)) {
							return fmt.Errorf("wrong specific media attribute: %v", doc.Attributes)
						}
					}
					output.(*tg.UpdatesBox).Updates = &tg.UpdateShortSentMessage{ID: 21, Date: 600}
				default:
					return fmt.Errorf("unexpected upload RPC %T", request)
				}
				return nil
			})
			metadata := core.Media{Kind: test.kind, MIME: test.mime, Name: test.name}
			message, err := provider.SendMedia(t.Context(), "chat:42", "didascalia", metadata, test.data, &core.Message{ID: "20", ChatID: "chat:42"})
			if err != nil || parts != 1 || messages != 1 || message.ID != "21" || message.Text != "didascalia" ||
				message.Media == nil || message.Media.Name != test.name || !message.Media.Provisional || !bytes.Equal(message.Media.Ref, deferredMediaRef) {
				t.Fatalf("upload returned %+v with parts=%d, messages=%d, error %v", message, parts, messages, err)
			}
		})
	}
}

func TestTelegramMediaAvoidsTransferWhenOverLimit(t *testing.T) {
	provider := rpcTestProvider(t, func(_ context.Context, input bin.Encoder, _ bin.Decoder) error {
		t.Fatalf("oversized media triggered an RPC: %T", input)
		return nil
	})
	media := core.Media{Kind: "document", Size: core.MaxMediaBytes + 1, Ref: attachmentRef('d', 99)}
	if _, err := provider.DownloadMedia(t.Context(), core.Message{ID: "19", ChatID: "user:42", Media: &media}); err == nil {
		t.Fatal("oversized media was accepted for download")
	}
	if _, err := provider.SendMedia(t.Context(), "user:42", "", media, make([]byte, core.MaxMediaBytes+1), nil); err == nil {
		t.Fatal("oversized media was accepted for upload")
	}
}

func TestTelegramSendsAnimatedStickerAndKeepsCaptionedFiles(t *testing.T) {
	const stickerMIME = "application/x-tgsticker"
	for _, test := range []struct {
		name, caption, mime string
		data                []byte
		native, rejected    bool
	}{
		{"native", "", stickerMIME, telegramStickerFixture(t), true, false},
		{"captioned", "didascalia", stickerMIME, telegramStickerFixture(t), false, false},
		{"rejected by Telegram", "", stickerMIME, telegramStickerFixture(t), true, true},
		{"invalid tgs", "", "text/plain", []byte("not a sticker"), false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			var parts, messages int
			var randomID int64
			provider := rpcTestProvider(t, func(_ context.Context, input bin.Encoder, output bin.Decoder) error {
				switch request := input.(type) {
				case *tg.UploadSaveFilePartRequest:
					parts++
					if !bytes.Equal(request.Bytes, test.data) {
						return fmt.Errorf("incorrect upload data")
					}
					output.(*tg.BoolBox).Bool = &tg.BoolTrue{}
				case *tg.MessagesSendMediaRequest:
					messages++
					doc, ok := request.Media.(*tg.InputMediaUploadedDocument)
					native := test.native && messages == 1
					if !ok || doc.MimeType != test.mime || doc.ForceFile == native || request.Message != test.caption ||
						!reflect.DeepEqual(request.ReplyTo, &tg.InputReplyToMessage{ReplyToMsgID: 20}) {
						return fmt.Errorf("incorrect sticker upload: %v", request)
					}
					expected := []tg.DocumentAttributeClass{&tg.DocumentAttributeFilename{FileName: "wave.tgs"}}
					if native {
						expected = append(expected, &tg.DocumentAttributeSticker{Stickerset: &tg.InputStickerSetEmpty{}},
							&tg.DocumentAttributeImageSize{W: 512, H: 512})
					}
					if !reflect.DeepEqual(doc.Attributes, expected) {
						return fmt.Errorf("incorrect sticker attributes: %v", doc.Attributes)
					}
					if test.rejected && messages == 1 {
						randomID = request.RandomID
						return tgerr.New(400, "MEDIA_INVALID")
					}
					if test.rejected && request.RandomID != randomID {
						return fmt.Errorf("changed randomID on sticker fallback")
					}
					output.(*tg.UpdatesBox).Updates = &tg.UpdateShortSentMessage{ID: 21, Date: 600}
				default:
					return fmt.Errorf("unexpected upload RPC %T", request)
				}
				return nil
			})
			metadata := core.Media{Kind: "document", MIME: stickerMIME, Name: "wave.tgs"}
			message, err := provider.SendMedia(t.Context(), "chat:42", test.caption, metadata, test.data, &core.Message{ID: "20", ChatID: "chat:42"})
			wantSends := 1
			if test.rejected {
				wantSends++
			}
			if err != nil || parts != 1 || messages != wantSends || message.Media == nil || message.Media.MIME != test.mime ||
				message.Media.Name != "wave.tgs" || !message.Media.Provisional || !bytes.Equal(message.Media.Ref, deferredMediaRef) {
				t.Fatalf("upload returned %+v with parts=%d, messages=%d, error %v", message, parts, messages, err)
			}
		})
	}
}

func TestTelegramInvalidPhotoUsesSameUploadAsFile(t *testing.T) {
	var randomID int64
	var sent, parts int
	provider := rpcTestProvider(t, func(_ context.Context, input bin.Encoder, output bin.Decoder) error {
		switch request := input.(type) {
		case *tg.UploadSaveFilePartRequest:
			parts++
			output.(*tg.BoolBox).Bool = &tg.BoolTrue{}
		case *tg.MessagesSendMediaRequest:
			sent++
			if sent == 1 {
				randomID = request.RandomID
				return tgerr.New(400, "PHOTO_INVALID_DIMENSIONS")
			}
			doc, ok := request.Media.(*tg.InputMediaUploadedDocument)
			if !ok || !doc.ForceFile || request.RandomID != randomID {
				return fmt.Errorf("photo fallback did not preserve upload and nonce")
			}
			output.(*tg.UpdatesBox).Updates = &tg.UpdateShortSentMessage{ID: 21, Date: 600}
		default:
			return fmt.Errorf("unexpected photo upload RPC %T", input)
		}
		return nil
	})
	_, err := provider.SendMedia(t.Context(), "chat:42", "", core.Media{Kind: "image", MIME: "image/png", Name: "foto.png"}, []byte("fixture"), nil)
	if err != nil || sent != 2 || parts != 1 {
		t.Fatalf("photo fallback: sent %d, parts %d, error %v", sent, parts, err)
	}
}

func movieFixture() []byte {
	box := func(name string, body []byte) []byte {
		data := make([]byte, len(body)+8)
		binary.BigEndian.PutUint32(data[:4], uint32(len(data)))
		copy(data[4:8], name)
		copy(data[8:], body)
		return data
	}
	movieHeader, trackHeader := make([]byte, 20), make([]byte, 84)
	binary.BigEndian.PutUint32(movieHeader[12:16], 1000)
	binary.BigEndian.PutUint32(movieHeader[16:20], 2000)
	binary.BigEndian.PutUint32(trackHeader[76:80], 640<<16)
	binary.BigEndian.PutUint32(trackHeader[80:84], 480<<16)
	return append(box("moov", append(box("mvhd", movieHeader), box("trak", box("tkhd", trackHeader))...)), box("mdat", nil)...)
}

func opusFixture() []byte {
	page := func(granule uint64, payload []byte) []byte {
		data := make([]byte, len(payload)+28)
		copy(data, "OggS")
		binary.LittleEndian.PutUint64(data[6:14], granule)
		data[26], data[27] = 1, byte(len(payload))
		copy(data[28:], payload)
		return data
	}
	header := make([]byte, 19)
	copy(header, "OpusHead")
	header[8], header[9] = 1, 1
	return append(page(0, header), page(24000, []byte{1})...)
}

func telegramStickerFixture(t *testing.T) []byte {
	t.Helper()
	var output bytes.Buffer
	zip := gzip.NewWriter(&output)
	if _, err := zip.Write([]byte(`{"v":"5.5.2","tgs":1,"w":512,"h":512,"fr":60,"ip":0,"op":60,"layers":[{"ty":4}]}`)); err != nil {
		t.Fatal(err)
	}
	if err := zip.Close(); err != nil {
		t.Fatal(err)
	}
	return output.Bytes()
}
