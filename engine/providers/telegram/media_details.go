package telegram

import (
	"encoding/binary"
	"mime"
	"path"
	"strings"
	"unicode"

	"chapp/core"
	"github.com/gotd/td/tg"
)

type telegramAttachment struct {
	media    core.Media
	location tg.InputFileLocationClass
}

func nativeAttachment(message *tg.Message) *telegramAttachment {
	if message.TTLPeriod > 0 {
		return nil
	}
	switch native := message.Media.(type) {
	case *tg.MessageMediaPhoto:
		if native == nil || native.TTLSeconds > 0 {
			return nil
		}
		photo, ok := native.Photo.(*tg.Photo)
		if !ok || photo == nil || photo.ID == 0 {
			return nil
		}
		size, label := photoDownloadSize(photo.Sizes)
		if size == 0 {
			return nil
		}
		return &telegramAttachment{
			media:    core.Media{Kind: "image", Name: "foto.jpg", MIME: "image/jpeg", Size: int64(size), Ref: attachmentRef('p', photo.ID)},
			location: photo.AsInputPhotoFileLocation(label),
		}
	case *tg.MessageMediaDocument:
		if native == nil || native.TTLSeconds > 0 {
			return nil
		}
		document, ok := native.Document.(*tg.Document)
		if !ok || document == nil || document.ID == 0 {
			return nil
		}
		return &telegramAttachment{
			media:    documentDetails(native, document),
			location: document.AsInputDocumentFileLocation(""),
		}
	default:
		return nil
	}
}

func attachmentRef(kind byte, id int64) []byte {
	var ref [10]byte
	ref[0], ref[1] = 1, kind
	binary.BigEndian.PutUint64(ref[2:], uint64(id))
	return ref[:]
}

func photoDownloadSize(sizes []tg.PhotoSizeClass) (int, string) {
	var best, oversized int
	var bestLabel, oversizedLabel string
	for _, value := range sizes {
		var size int
		var label string
		switch value := value.(type) {
		case *tg.PhotoSize:
			size, label = value.Size, value.Type
		case *tg.PhotoSizeProgressive:
			label = value.Type
			for _, prefix := range value.Sizes {
				size = max(size, prefix)
			}
		}
		if size <= 0 || label == "" {
			continue
		}
		if size > core.MaxMediaBytes {
			if oversized == 0 || size < oversized {
				oversized, oversizedLabel = size, label
			}
		} else if size > best {
			best, bestLabel = size, label
		}
	}
	if best == 0 {
		return oversized, oversizedLabel
	}
	return best, bestLabel
}

func documentDetails(native *tg.MessageMediaDocument, document *tg.Document) core.Media {
	var filename string
	var sticker bool
	video, audio := native.Video || native.Round, native.Voice
	for _, attribute := range document.Attributes {
		switch attribute := attribute.(type) {
		case *tg.DocumentAttributeFilename:
			filename = cleanMediaName(attribute.FileName)
		case *tg.DocumentAttributeVideo:
			video = true
		case *tg.DocumentAttributeAudio:
			audio = true
		case *tg.DocumentAttributeSticker:
			sticker = true
		}
	}
	mediaType := baseMIME(document.MimeType)
	if mediaType == "" {
		mediaType = baseMIME(mime.TypeByExtension(path.Ext(filename)))
	}
	if mediaType == "" {
		mediaType = "application/octet-stream"
	}
	if sticker && (mediaType == "application/gzip" || mediaType == "application/x-gzip" ||
		(mediaType == "application/octet-stream" && strings.EqualFold(path.Ext(filename), ".tgs"))) {
		mediaType = core.TelegramStickerMIME
	}
	kind := "document"
	switch {
	case mediaType == core.TelegramStickerMIME:
		filename = core.TelegramStickerName(filename)
	case strings.HasPrefix(mediaType, "image/"):
		kind = "image"
	case video || strings.HasPrefix(mediaType, "video/"):
		kind = "video"
	case audio || strings.HasPrefix(mediaType, "audio/"):
		kind = "audio"
	}
	if filename == "" {
		filename = defaultMediaName(kind, mediaType)
	}
	return core.Media{Kind: kind, Name: filename, MIME: mediaType, Size: document.Size, Ref: attachmentRef('d', document.ID)}
}

func baseMIME(value string) string {
	mediaType, _, err := mime.ParseMediaType(value)
	if err != nil {
		return ""
	}
	return mediaType
}

func cleanMediaName(value string) string {
	value = path.Base(strings.ReplaceAll(value, "\\", "/"))
	value = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, value))
	switch value {
	case ".", "..", "/":
		return ""
	default:
		return value
	}
}

func defaultMediaName(kind, mediaType string) string {
	name := "allegato"
	switch kind {
	case "image":
		name = "foto"
	case "video":
		name = "video"
	case "audio":
		name = "audio"
	}
	if extensions, _ := mime.ExtensionsByType(mediaType); len(extensions) > 0 {
		return name + extensions[0]
	}
	return name + ".bin"
}
