package core

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"
)

type mediaFile struct {
	Path        string `json:"path"`
	StickerPath string `json:"stickerPath,omitempty"`
	UploadID    string `json:"uploadID,omitempty"`
}

var errMediaSize = errors.New("Scegli un file non vuoto fino a 32 MiB")

func safeMediaName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == ':' {
			return -1
		}
		return r
	}, name)
	name = strings.TrimLeft(strings.TrimSpace(name), ".")
	if name == "" || name == "/" {
		return "Allegato"
	}
	for len(name) > 220 {
		_, n := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-n]
	}
	return name
}

func (m Media) label(provider string) string {
	if provider == "telegram" && baseMediaMIME(m.MIME) == TelegramStickerMIME {
		return "Sticker animato"
	}
	switch m.Kind {
	case "sticker":
		if m.Animated {
			return "Sticker animato"
		}
		return "Sticker"
	case "image":
		return "Foto"
	case "video":
		return "Video"
	case "audio":
		return "Audio"
	default:
		return safeMediaName(m.Name)
	}
}

const unsupportedMessagePreview = "Unsupported message"

func (m Message) preview(provider string) string {
	if m.Text != "" {
		return m.Text
	}
	if m.Unsupported != nil {
		return unsupportedMessagePreview
	}
	if m.Media != nil {
		return m.Media.label(provider)
	}
	return ""
}

func identifyMedia(name string, data []byte) Media {
	name = safeMediaName(name)
	if IsTelegramSticker(data) {
		return Media{Kind: "document", MIME: TelegramStickerMIME, Name: TelegramStickerName(name), Size: int64(len(data))}
	}
	ext := strings.ToLower(filepath.Ext(name))
	contentType := http.DetectContentType(data)
	// ISO base media audio, HEIC and some document formats share containers.
	switch ext {
	case ".m4a":
		contentType = "audio/mp4"
	case ".heic", ".heif":
		contentType = "image/" + ext[1:]
	case ".mov":
		contentType = "video/quicktime"
	case ".opus", ".ogg":
		contentType = "audio/ogg"
	default:
		if contentType == "application/octet-stream" || contentType == "application/zip" {
			if hint := mime.TypeByExtension(ext); hint != "" {
				contentType = hint
			}
		}
	}
	contentType, _, _ = strings.Cut(contentType, ";")
	if contentType == TelegramStickerMIME {
		contentType = "application/octet-stream"
	}
	kind := "document"
	switch strings.SplitN(contentType, "/", 2)[0] {
	case "image":
		if contentType != "image/svg+xml" {
			kind = "image"
		}
	case "video":
		kind = "video"
	case "audio":
		kind = "audio"
	}
	return Media{Kind: kind, MIME: contentType, Name: name, Size: int64(len(data))}
}

func baseMediaMIME(value string) string {
	mediaType, _, _ := strings.Cut(value, ";")
	return strings.ToLower(strings.TrimSpace(mediaType))
}

// IPC only accepts a one-use token for an engine-created staging file. The
// engine never opens a caller-supplied local path or uses a sender's filename.
func (s *Store) prepareMedia() (mediaFile, error) {
	dir := filepath.Join(s.dir, "media", "pending")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return mediaFile{}, err
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return mediaFile{}, err
	}
	id := hex.EncodeToString(nonce[:])
	path := filepath.Join(dir, id)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return mediaFile{}, err
	}
	return mediaFile{Path: path, UploadID: id}, f.Close()
}

func (s *Store) takeUpload(id string) ([]byte, error) {
	invalid := errors.New("Allegato scaduto o non disponibile. Selezionalo di nuovo.")
	if _, err := hex.DecodeString(id); err != nil || len(id) != 32 {
		return nil, invalid
	}
	path := filepath.Join(s.dir, "media", "pending", id)
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, invalid
	}
	defer file.Close()
	if err = os.Remove(path); err != nil {
		return nil, invalid
	}
	stat, err := file.Stat()
	if err != nil || !stat.Mode().IsRegular() {
		return nil, invalid
	}
	if stat.Size() <= 0 || stat.Size() > MaxMediaBytes {
		return nil, errMediaSize
	}
	data := make([]byte, stat.Size())
	if _, err := io.ReadFull(file, data); err != nil {
		return nil, invalid
	}
	return data, nil
}

// Only use known preview extensions. A remote filename cannot turn an attachment into an app.
func (s *Store) mediaPath(provider string, m Message) string {
	ext := map[string]string{
		"image/jpeg": "jpg", "image/png": "png", "image/webp": "webp", "image/gif": "gif", "image/heic": "heic",
		"image/heif": "heif", "image/tiff": "tiff", "image/bmp": "bmp", "video/mp4": "mp4", "video/quicktime": "mov",
		"video/webm": "webm", "audio/mpeg": "mp3", "audio/mp4": "m4a", "audio/ogg": "ogg", "audio/opus": "opus",
		"audio/wav": "wav", "audio/x-wav": "wav", "audio/wave": "wav", "audio/aac": "aac", "audio/flac": "flac",
		"application/pdf": "pdf", "text/plain": "txt", "text/csv": "csv", "application/zip": "zip",
		TelegramStickerMIME: "tgs",
		"application/was":   "was",
		"application/vnd.openxmlformats-officedocument.wordprocessingml.document":   "docx",
		"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":         "xlsx",
		"application/vnd.openxmlformats-officedocument.presentationml.presentation": "pptx",
	}[baseMediaMIME(m.Media.MIME)]
	if ext == "" {
		ext = "bin"
	}
	key := sha256.Sum256([]byte(fmt.Sprintf("%q/%q/%q/%q", provider, m.ChatID, m.ID, m.Media.Version)))
	return filepath.Join(s.dir, "media", fmt.Sprintf("%x.%s", key, ext))
}

func cacheMedia(path string, data []byte) error {
	if len(data) == 0 || len(data) > MaxMediaBytes {
		return errMediaSize
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".partial-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func cachedMedia(path string) bool {
	stat, err := os.Lstat(path)
	return err == nil && stat.Mode().IsRegular() && stat.Size() > 0 && stat.Size() <= MaxMediaBytes
}

func (e *Engine) mediaRequest(ctx context.Context, p Provider, req Request) (any, error) {
	source, ok := p.(MediaProvider)
	if !ok {
		return nil, errors.New("Questo servizio non supporta gli allegati")
	}
	if req.Method == "prepareMedia" {
		return e.store.prepareMedia()
	}
	select {
	case e.mediaSlots <- struct{}{}:
		defer func() { <-e.mediaSlots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if req.Method == "sendMedia" {
		return e.send(ctx, p, req)
	}
	msg, err := e.store.message(req.Provider, req.ChatID, req.MessageID)
	if err != nil {
		return nil, err
	}
	if msg.Media == nil {
		return nil, errors.New("Questo messaggio non contiene allegati")
	}
	path := e.store.mediaPath(req.Provider, msg)
	if cachedMedia(path) {
		return cachedAttachment(path, msg.Media), nil
	}
	if strings.HasSuffix(path, ".tgs") {
		// Earlier releases cached this MIME type with the generic .bin suffix.
		if legacy := strings.TrimSuffix(path, ".tgs") + ".bin"; cachedMedia(legacy) {
			return mediaFile{Path: legacy}, nil
		}
	}
	if msg.Media.Size > MaxMediaBytes {
		return nil, errMediaSize
	}
	if !e.ready(req.Provider) {
		return nil, errors.New("Collega l’account per scaricare l’allegato")
	}
	data, err := source.DownloadMedia(ctx, msg)
	if err != nil {
		return nil, errors.New("Allegato non disponibile. Riprova più tardi.")
	}
	if err := cacheMedia(path, data); err != nil {
		return nil, err
	}
	return cachedAttachment(path, msg.Media), nil
}
