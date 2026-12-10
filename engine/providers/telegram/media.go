package telegram

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"path"
	"strconv"

	"chapp/core"
	"github.com/gotd/td/crypto"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

var _ core.MediaProvider = (*Provider)(nil)

var deferredMediaRef = attachmentRef('m', 0)

func (p *Provider) SendMedia(ctx context.Context, chatID, caption string, media core.Media, data []byte, replyTo *core.Message) (core.Message, error) {
	if len(data) == 0 || len(data) > core.MaxMediaBytes {
		return core.Message{}, errors.New("L’allegato Telegram deve avere una dimensione compresa tra 1 byte e 32 MiB")
	}
	switch media.Kind {
	case "image", "video", "audio", "document":
	default:
		return core.Message{}, errors.New("Tipo di allegato Telegram non valido")
	}
	reply, err := replyTarget(chatID, replyTo)
	if err != nil {
		return core.Message{}, err
	}
	conn, peer, err := p.connectedPeer(ctx, chatID)
	if err != nil {
		return core.Message{}, err
	}
	media.Name = cleanMediaName(media.Name)
	media.MIME = baseMIME(media.MIME)
	if media.MIME == "" {
		media.MIME = baseMIME(mime.TypeByExtension(path.Ext(media.Name)))
	}
	if media.MIME == "" {
		media.MIME = baseMIME(http.DetectContentType(data))
	}
	if core.IsTelegramSticker(data) {
		media.Kind = "document"
		media.MIME = core.TelegramStickerMIME
		media.Name = core.TelegramStickerName(media.Name)
	} else if media.MIME == core.TelegramStickerMIME {
		media.Kind = "document"
		media.MIME = baseMIME(http.DetectContentType(data))
	}
	// Telegram stickers have no caption. A captioned TGS travels as a file.
	nativeSticker := media.MIME == core.TelegramStickerMIME && caption == ""
	if media.Name == "" {
		media.Name = defaultMediaName(media.Kind, media.MIME)
	}
	media.Size = int64(len(data))
	file, err := conn.client.Client().Uploader().FromBytes(ctx, media.Name, data)
	if err != nil {
		return core.Message{}, fmt.Errorf("Caricamento dell’allegato Telegram: %w", err)
	}
	randomID, err := crypto.RandInt64(rand.Reader)
	if err != nil {
		return core.Message{}, err
	}
	request := &tg.MessagesSendMediaRequest{
		Peer: peer, RandomID: randomID, Message: caption,
		Media: telegramUpload(file, media, data, nativeSticker),
	}
	if doc, ok := request.Media.(*tg.InputMediaUploadedDocument); ok {
		media.MIME = doc.MimeType
	}
	if reply != nil {
		request.SetReplyTo(reply)
	}
	result, err := conn.client.API().MessagesSendMedia(ctx, request)
	if _, photo := request.Media.(*tg.InputMediaUploadedPhoto); photo && tgerr.Is(err,
		tg.ErrPhotoInvalidDimensions, tg.ErrImageProcessFailed, tg.ErrPhotoContentTypeInvalid, tg.ErrPhotoExtInvalid) {
		// Telegram rejected the photo form. The same bytes can be sent as a file.
		fileMedia := media
		fileMedia.Kind = "document"
		request.Media = telegramUpload(file, fileMedia, data, false)
		result, err = conn.client.API().MessagesSendMedia(ctx, request)
	}
	if nativeSticker && tgerr.Is(err, tg.ErrMediaFileInvalid, tg.ErrMediaInvalid, tg.ErrStickerDocumentInvalid,
		tg.ErrStickerFileInvalid, tg.ErrStickerInvalid, tg.ErrStickerMimeInvalid, tg.ErrStickerTgsNotgs, tg.ErrStickerTgsNodoc) {
		// A definitive sticker validation error permits reusing the upload and random ID as a file.
		request.Media = telegramUpload(file, media, data, false)
		result, err = conn.client.API().MessagesSendMedia(ctx, request)
	}
	if err != nil {
		return core.Message{}, fmt.Errorf("Invio dell’allegato Telegram: %w", err)
	}
	message, err := conn.confirmSend(ctx, result, chatID, caption, randomID)
	if err != nil {
		return core.Message{}, err
	}
	if message.Media == nil {
		media.Ref = bytes.Clone(deferredMediaRef)
		media.Provisional = true
		message.Media = &media
	}
	return message, nil
}

func telegramUpload(file tg.InputFileClass, media core.Media, data []byte, nativeSticker bool) tg.InputMediaClass {
	if media.Kind == "image" && (media.MIME == "image/jpeg" || media.MIME == "image/png") {
		return &tg.InputMediaUploadedPhoto{File: file}
	}
	doc := &tg.InputMediaUploadedDocument{
		File: file, MimeType: media.MIME, ForceFile: media.Kind == "document",
		Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeFilename{FileName: media.Name}},
	}
	switch {
	case nativeSticker:
		doc.ForceFile = false
		doc.Attributes = append(doc.Attributes,
			&tg.DocumentAttributeSticker{Stickerset: &tg.InputStickerSetEmpty{}},
			&tg.DocumentAttributeImageSize{W: 512, H: 512})
	case media.Kind == "image" && media.MIME == "image/gif":
		doc.Attributes = append(doc.Attributes, &tg.DocumentAttributeAnimated{})
	case media.Kind == "video":
		doc.Attributes = append(doc.Attributes, telegramVideoAttribute(data))
	case media.Kind == "audio":
		audio := &tg.DocumentAttributeAudio{}
		if duration, ok := opusDuration(data); ok {
			audio.Voice, audio.Duration = true, duration
			doc.MimeType = "audio/ogg"
		}
		doc.Attributes = append(doc.Attributes, audio)
	}
	return doc
}

func (p *Provider) DownloadMedia(ctx context.Context, message core.Message) ([]byte, error) {
	if message.Media == nil || len(message.Media.Ref) != len(deferredMediaRef) || message.Media.Ref[0] != 1 {
		return nil, errors.New("Allegato Telegram non disponibile")
	}
	if message.Media.Size > core.MaxMediaBytes {
		return nil, errors.New("L’allegato Telegram supera il limite di 32 MiB")
	}
	id, err := strconv.ParseInt(message.ID, 10, 32)
	if err != nil || id < 1 || strconv.FormatInt(id, 10) != message.ID {
		return nil, errors.New("Messaggio dell’allegato Telegram non valido")
	}
	conn, input, err := p.connectedPeer(ctx, message.ChatID)
	if err != nil {
		return nil, err
	}
	attachment, err := conn.refreshMedia(ctx, input, message.ChatID, int(id))
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(message.Media.Ref, deferredMediaRef) && !bytes.Equal(message.Media.Ref, attachment.media.Ref) {
		return nil, errors.New("L’allegato Telegram è cambiato")
	}
	if attachment.media.Size > core.MaxMediaBytes {
		return nil, errors.New("L’allegato Telegram supera il limite di 32 MiB")
	}
	var output mediaBuffer
	download := conn.client.Client().Download(attachment.location).WithRefresh(func(ctx context.Context) (tg.InputFileLocationClass, error) {
		fresh, err := conn.refreshMedia(ctx, input, message.ChatID, int(id))
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(attachment.media.Ref, fresh.media.Ref) || attachment.media.Size != fresh.media.Size {
			return nil, errors.New("L’allegato Telegram è cambiato")
		}
		if photo, ok := attachment.location.(*tg.InputPhotoFileLocation); ok {
			if refreshed, ok := fresh.location.(*tg.InputPhotoFileLocation); !ok || refreshed.ThumbSize != photo.ThumbSize {
				return nil, errors.New("La versione della foto Telegram è cambiata")
			}
		}
		return fresh.location, nil
	})
	if _, err := download.Stream(ctx, &output); err != nil {
		return nil, fmt.Errorf("Download dell’allegato Telegram: %w", err)
	}
	if output.data.Len() == 0 {
		return nil, errors.New("Telegram ha restituito un allegato vuoto")
	}
	return output.data.Bytes(), nil
}

func (c *connection) refreshMedia(ctx context.Context, peer tg.InputPeerClass, chat string, id int) (*telegramAttachment, error) {
	ids := []tg.InputMessageClass{&tg.InputMessageID{ID: id}}
	var result tg.MessagesMessagesClass
	var err error
	api := c.client.API()
	if channel, ok := peer.(*tg.InputPeerChannel); ok {
		result, err = api.ChannelsGetMessages(ctx, &tg.ChannelsGetMessagesRequest{
			Channel: &tg.InputChannel{ChannelID: channel.ChannelID, AccessHash: channel.AccessHash}, ID: ids,
		})
	} else {
		result, err = api.MessagesGetMessages(ctx, ids)
	}
	if err != nil {
		return nil, fmt.Errorf("Ricerca dell’allegato Telegram: %w", err)
	}
	if page, ok := result.AsModified(); ok {
		for _, value := range page.GetMessages() {
			if native, ok := value.(*tg.Message); ok && native.ID == id && chatID(native.PeerID) == chat {
				if media := nativeAttachment(native); media != nil {
					return media, nil
				}
			}
		}
	}
	return nil, errors.New("L’allegato non è più disponibile su Telegram")
}

type mediaBuffer struct {
	data bytes.Buffer
}

func (b *mediaBuffer) Write(part []byte) (int, error) {
	if len(part) > core.MaxMediaBytes-b.data.Len() {
		return 0, errors.New("L’allegato Telegram supera il limite di 32 MiB")
	}
	return b.data.Write(part)
}
