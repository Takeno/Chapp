package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/textproto"
	"strings"
	"time"
	"unicode"

	"chapp/core"
)

var _ core.MediaProvider = (*Provider)(nil)
var _ core.StickerSender = (*Provider)(nil)

func (p *Provider) SendSticker(ctx context.Context, original core.Message) (core.Message, error) {
	id := nativeStickerID(original.Media)
	if id == "" || !validID(original.ID) {
		return core.Message{}, errors.New("Sticker Discord non disponibile.")
	}
	return p.write(ctx, original.ChatID, outgoing{stickerID: id})
}

func (p *Provider) SendMedia(ctx context.Context, chatID, caption string, media core.Media, data []byte, reply *core.Message) (core.Message, error) {
	if len(data) == 0 || len(data) > core.MaxMediaBytes {
		return core.Message{}, errors.New("Scegli un file non vuoto fino a 32 MiB.")
	}
	if media.Name == "" || strings.ContainsAny(media.Name, "/\\") || strings.IndexFunc(media.Name, unicode.IsControl) >= 0 {
		return core.Message{}, errors.New("Nome allegato non valido.")
	}
	return p.write(ctx, chatID, outgoing{text: caption, reply: reply, media: &media, data: data})
}

func (a apiClient) upload(ctx context.Context, token, path string, body map[string]any, media core.Media, data []byte, out *message) error {
	body["attachments"] = []map[string]any{{"id": 0, "filename": media.Name}}
	payload, err := json.Marshal(body)
	if err != nil {
		return errUnavailable
	}
	var envelope bytes.Buffer
	form := multipart.NewWriter(&envelope)
	if err := form.WriteField("payload_json", string(payload)); err != nil {
		return errUnavailable
	}
	mimeType, _, err := mime.ParseMediaType(media.MIME)
	if err != nil || !strings.Contains(mimeType, "/") {
		mimeType = "application/octet-stream"
	}
	header := make(textproto.MIMEHeader)
	header.Set("Content-Disposition", `form-data; name="files[0]"; filename="`+strings.ReplaceAll(media.Name, `"`, `\"`)+`"`)
	header.Set("Content-Type", mimeType)
	if _, err := form.CreatePart(header); err != nil {
		return errUnavailable
	}
	// Stream the original bytes between the two boundaries without copying the file.
	split := envelope.Len()
	if err := form.Close(); err != nil {
		return errUnavailable
	}
	reader := io.MultiReader(bytes.NewReader(envelope.Bytes()[:split]), bytes.NewReader(data), bytes.NewReader(envelope.Bytes()[split:]))
	client := *a.http
	client.Timeout = 2 * time.Minute
	a.http = &client
	return a.requestBody(ctx, token, "POST", path, form.FormDataContentType(), reader, int64(envelope.Len()+len(data)), out)
}
