package whatsapp

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"math"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode"

	"chapp/core"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

const (
	maxMediaPath      = 2048
	stickerLottieMIME = "application/was"
)

var _ core.MediaProvider = (*Provider)(nil)

type mediaReference struct {
	Path          string `json:"path"`
	Key           []byte `json:"key"`
	FileHash      []byte `json:"fileHash"`
	EncryptedHash []byte `json:"encryptedHash"`
}

func validMediaPath(value string) bool {
	if len(value) > maxMediaPath || !strings.HasPrefix(value, "/") || strings.HasPrefix(value, "//") || strings.ContainsAny(value, "\\#\r\n") {
		return false
	}
	u, err := url.ParseRequestURI(value)
	return err == nil && u.Host == "" && u.Scheme == "" && u.User == nil && u.Path != ""
}

func (r mediaReference) valid() bool {
	return validMediaPath(r.Path) && len(r.Key) == 32 && len(r.FileHash) == sha256.Size &&
		len(r.EncryptedHash) == sha256.Size && !bytes.Equal(r.FileHash, r.EncryptedHash)
}

func referenceForMedia(message whatsmeow.DownloadableMessage) []byte {
	ref := mediaReference{Path: message.GetDirectPath(), Key: message.GetMediaKey(), FileHash: message.GetFileSHA256(), EncryptedHash: message.GetFileEncSHA256()}
	if !ref.valid() {
		return nil
	}
	data, _ := json.Marshal(ref)
	return data
}

func nativeMediaType(kind string) whatsmeow.MediaType {
	switch kind {
	case "image":
		return whatsmeow.MediaImage
	case "sticker":
		return whatsmeow.GetMediaType(&waE2E.StickerMessage{})
	case "video":
		return whatsmeow.MediaVideo
	case "audio":
		return whatsmeow.MediaAudio
	case "document":
		return whatsmeow.MediaDocument
	default:
		return ""
	}
}

func (p *Provider) DownloadMedia(ctx context.Context, message core.Message) ([]byte, error) {
	media := message.Media
	if media == nil || len(media.Ref) == 0 || len(media.Ref) > 2*maxMediaPath {
		return nil, errors.New("allegato WhatsApp non disponibile")
	}
	if media.Size > core.MaxMediaBytes {
		return nil, errMediaTooLarge
	}
	var ref mediaReference
	mediaType := nativeMediaType(media.Kind)
	if err := json.Unmarshal(media.Ref, &ref); err != nil || !ref.valid() || mediaType == "" {
		return nil, errors.New("riferimento dell’allegato WhatsApp non valido")
	}
	active, err := p.connectedSession(ctx)
	if err != nil {
		return nil, err
	}
	ctx, cancel := active.requestContext(ctx)
	defer cancel()
	ctx, cancelTimeout := context.WithTimeout(ctx, 60*time.Second)
	defer cancelTimeout()
	// WhatsApp's encrypted framing adds one AES block of padding at most and a 10-byte MAC.
	ctx = context.WithValue(ctx, mediaLimitKey{}, int64(core.MaxMediaBytes+aes.BlockSize+10))
	if !strings.Contains(ref.Path, "?") {
		ref.Path += "?"
	}
	data, err := active.client.DownloadMediaWithPath(ctx, ref.Path, ref.EncryptedHash, ref.FileHash, ref.Key, mediaType, "", false)
	if err != nil {
		return nil, mediaError(err, "download dell’allegato WhatsApp non riuscito")
	}
	if len(data) > core.MaxMediaBytes {
		return nil, errMediaTooLarge
	}
	return data, nil
}

func (p *Provider) SendMedia(ctx context.Context, chatID, caption string, media core.Media, data []byte, replyTo *core.Message) (core.Message, error) {
	chat, err := parseChatID(chatID)
	if err != nil {
		return core.Message{}, err
	}
	if err := validateReplyTarget(chatID, replyTo); err != nil {
		return core.Message{}, err
	}
	media, voice, err := prepareMediaUpload(media, data, caption)
	if err != nil {
		return core.Message{}, err
	}
	active, err := p.connectedSession(ctx)
	if err != nil {
		return core.Message{}, err
	}
	ctx, cancel := active.requestContext(ctx)
	defer cancel()
	ctx, cancelTimeout := context.WithTimeout(ctx, 90*time.Second)
	defer cancelTimeout()
	quote, err := active.quoteForReply(ctx, replyTo)
	if err != nil {
		return core.Message{}, mediaError(err, "citazione WhatsApp non disponibile")
	}
	// Use the SDK's encrypted upload and copy the returned metadata into the protocol payload.
	// https://pkg.go.dev/go.mau.fi/whatsmeow#Client.Upload
	uploaded, err := active.client.Upload(ctx, data, nativeMediaType(media.Kind))
	if err != nil {
		return core.Message{}, mediaError(err, "caricamento dell’allegato WhatsApp non riuscito")
	}
	if u, err := url.Parse(uploaded.URL); err != nil || !validWhatsAppCDNURL(u) {
		uploaded.URL = ""
	}
	payload := buildUploadedMedia(media, uploaded, caption, quote, voice)
	media.Ref = referenceForMedia(mediaAttachment(payload).media)
	if len(media.Ref) == 0 || uploaded.FileLength != uint64(len(data)) {
		return core.Message{}, errors.New("WhatsApp ha restituito un riferimento non valido per l’allegato")
	}
	response, err := active.client.SendMessage(ctx, chat, payload)
	if err != nil {
		return core.Message{}, mediaError(err, "invio dell’allegato WhatsApp non riuscito")
	}
	message, err := confirmedMessage(response, chatID, caption)
	if err != nil {
		return core.Message{}, err
	}
	message.Media = &media
	return message, nil
}

func prepareMediaUpload(media core.Media, data []byte, caption string) (core.Media, bool, error) {
	if len(data) == 0 {
		return core.Media{}, false, errors.New("allegato WhatsApp vuoto")
	}
	if len(data) > core.MaxMediaBytes {
		return core.Media{}, false, errMediaTooLarge
	}
	if media.Kind == "sticker" || nativeMediaType(media.Kind) == "" {
		return core.Media{}, false, errors.New("tipo di allegato WhatsApp non supportato")
	}
	sniffed := http.DetectContentType(data)
	base, params, err := mime.ParseMediaType(media.MIME)
	if err != nil || !strings.Contains(base, "/") || sniffed == "image/gif" {
		base, params, _ = mime.ParseMediaType(sniffed)
	}
	if base == "image/gif" || (media.Kind == "audio" && caption != "") {
		// Animated GIF playback is video in WhatsApp, and native audio has no caption field.
		media.Kind = "document"
	}
	if sniffed == "application/ogg" && bytes.Contains(data[:min(len(data), 4096)], []byte("OpusHead")) {
		base, params = "audio/ogg", map[string]string{"codecs": "opus"}
	}
	media.MIME = mime.FormatMediaType(base, params)
	media.Name = attachmentName(media.Name, media.Kind, base)
	media.Size, media.Ref = int64(len(data)), nil
	return media, media.Kind == "audio" && base == "audio/ogg" && params["codecs"] == "opus", nil
}

func mediaError(err error, fallback string) error {
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded, errMediaTooLarge} {
		if errors.Is(err, cause) {
			return cause
		}
	}
	if errors.Is(err, whatsmeow.ErrMediaDownloadFailedWith404) || errors.Is(err, whatsmeow.ErrMediaDownloadFailedWith410) {
		return errors.New("allegato WhatsApp scaduto o non più disponibile")
	}
	return errors.New(fallback)
}

func attachmentName(name, kind, mimeType string) string {
	name = path.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name))
	if name != "" && name != "." && name != ".." && name != "/" {
		return name
	}
	if extensions, _ := mime.ExtensionsByType(mimeType); len(extensions) > 0 {
		return kind + extensions[0]
	}
	return kind
}

type downloadableAttachment interface {
	whatsmeow.DownloadableMessage
	GetFileLength() uint64
	GetMimetype() string
	GetContextInfo() *waE2E.ContextInfo
}

type attachment struct {
	media               downloadableAttachment
	kind, caption, name string
	viewOnce            bool
}

func mediaAttachment(content *waE2E.Message) attachment {
	switch {
	case content.GetImageMessage() != nil:
		m := content.GetImageMessage()
		return attachment{media: m, kind: "image", caption: m.GetCaption(), viewOnce: m.GetViewOnce()}
	case content.GetVideoMessage() != nil:
		m := content.GetVideoMessage()
		return attachment{media: m, kind: "video", caption: m.GetCaption(), viewOnce: m.GetViewOnce()}
	case content.GetPtvMessage() != nil:
		m := content.GetPtvMessage()
		return attachment{media: m, kind: "video", caption: m.GetCaption(), viewOnce: m.GetViewOnce()}
	case content.GetAudioMessage() != nil:
		m := content.GetAudioMessage()
		return attachment{media: m, kind: "audio", viewOnce: m.GetViewOnce()}
	case content.GetDocumentMessage() != nil:
		m := content.GetDocumentMessage()
		return attachment{media: m, kind: "document", caption: m.GetCaption(), name: firstText(m.GetFileName(), m.GetTitle())}
	case content.GetStickerMessage() != nil:
		return attachment{media: content.GetStickerMessage(), kind: "sticker"}
	default:
		return attachment{}
	}
}

func stickerFormat(sticker *waE2E.StickerMessage, wrappedLottie bool) (contentType string, animated bool) {
	base, _, _ := mime.ParseMediaType(sticker.GetMimetype())
	if wrappedLottie || sticker.GetIsLottie() || base == stickerLottieMIME {
		return stickerLottieMIME, true
	}
	return "image/webp", sticker.GetIsAnimated()
}

func (a attachment) metadata(wrappedLottie bool) *core.Media {
	size := int64(min(a.media.GetFileLength(), math.MaxInt64))
	metadata := &core.Media{Kind: a.kind, Size: size}
	if sticker, ok := a.media.(*waE2E.StickerMessage); ok {
		if sticker.GetMimetype() == "" && len(sticker.GetFileSHA256()) != sha256.Size {
			return nil
		}
		metadata.MIME, metadata.Animated = stickerFormat(sticker, wrappedLottie)
		metadata.Name = "sticker.webp"
		if metadata.MIME == stickerLottieMIME {
			metadata.Name = "sticker.was"
		}
	} else {
		metadata.Name, metadata.MIME = a.nameAndMIME()
	}
	if size <= core.MaxMediaBytes {
		metadata.Ref = referenceForMedia(a.media)
	}
	return metadata
}

func (a attachment) nameAndMIME() (name, contentType string) {
	base, params, err := mime.ParseMediaType(a.media.GetMimetype())
	if err != nil {
		switch a.kind {
		case "image":
			base = "image/jpeg"
		case "video":
			base = "video/mp4"
		case "audio":
			base = "audio/ogg"
		default:
			base = "application/octet-stream"
		}
	}
	return attachmentName(a.name, a.kind, base), mime.FormatMediaType(base, params)
}

func buildUploadedMedia(media core.Media, up whatsmeow.UploadResponse, caption string, quote *waE2E.ContextInfo, ptt bool) *waE2E.Message {
	mediaURL, directPath := proto.String(up.URL), proto.String(up.DirectPath)
	mimeType, length := proto.String(media.MIME), proto.Uint64(up.FileLength)
	switch media.Kind {
	case "image":
		return &waE2E.Message{ImageMessage: &waE2E.ImageMessage{
			URL: mediaURL, DirectPath: directPath, Mimetype: mimeType, FileLength: length,
			FileSHA256: up.FileSHA256, FileEncSHA256: up.FileEncSHA256, MediaKey: up.MediaKey,
			Caption: proto.String(caption), ContextInfo: quote,
		}}
	case "video":
		return &waE2E.Message{VideoMessage: &waE2E.VideoMessage{
			URL: mediaURL, DirectPath: directPath, Mimetype: mimeType, FileLength: length,
			FileSHA256: up.FileSHA256, FileEncSHA256: up.FileEncSHA256, MediaKey: up.MediaKey,
			Caption: proto.String(caption), ContextInfo: quote, StreamingSidecar: up.StreamingSidecar,
			GifPlayback: proto.Bool(media.MIME == "video/mp4" && strings.EqualFold(path.Ext(media.Name), ".gif")),
		}}
	case "audio":
		return &waE2E.Message{AudioMessage: &waE2E.AudioMessage{
			URL: mediaURL, DirectPath: directPath, Mimetype: mimeType, FileLength: length,
			FileSHA256: up.FileSHA256, FileEncSHA256: up.FileEncSHA256, MediaKey: up.MediaKey,
			PTT: proto.Bool(ptt), ContextInfo: quote, StreamingSidecar: up.StreamingSidecar,
		}}
	case "document":
		return &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{
			URL: mediaURL, DirectPath: directPath, Mimetype: mimeType, FileLength: length,
			FileSHA256: up.FileSHA256, FileEncSHA256: up.FileEncSHA256, MediaKey: up.MediaKey,
			FileName: proto.String(media.Name), Title: proto.String(media.Name), Caption: proto.String(caption), ContextInfo: quote,
		}}
	default:
		return &waE2E.Message{}
	}
}
