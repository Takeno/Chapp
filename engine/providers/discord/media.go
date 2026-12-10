package discord

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode"

	"chapp/core"
)

const (
	discordCDN   = "cdn.discordapp.com"
	discordProxy = "media.discordapp.net"
	maxMediaURL  = 4096
)

type attachment struct {
	ID          string
	Filename    string
	Title       string
	ContentType string `json:"content_type"`
	Size        int64
	URL         string
	ProxyURL    string `json:"proxy_url"`
}

type sticker struct {
	ID     string
	Name   string
	Format int `json:"format_type"`
}

type embed struct {
	Type      string
	Video     embedAsset
	Image     embedAsset
	Thumbnail embedAsset
}

type embedAsset struct {
	ProxyURL string `json:"proxy_url"`
}

type mediaSource struct {
	media core.Media
	url   *url.URL
}

func (m message) media() *core.Media {
	if source := m.primaryMedia(); source != nil {
		return &source.media
	}
	return nil
}

// The engine stores one media item per message. Prefer the first valid file,
// then a native sticker, then the animated rendition of a link preview.
func (m message) primaryMedia() *mediaSource {
	for _, a := range m.Attachments {
		if source := a.source(m); source != nil {
			return source
		}
	}
	for _, s := range m.Stickers {
		if source := s.source(); source != nil {
			return source
		}
	}
	for _, e := range m.Embeds {
		if source := e.source(m); source != nil {
			return source
		}
	}
	return nil
}

func newMediaSource(u *url.URL, ref string, media core.Media) *mediaSource {
	media.Ref = []byte(ref)
	version := sha256.Sum256(media.Ref)
	media.Version = hex.EncodeToString(version[:12])
	return &mediaSource{media: media, url: u}
}

func (a attachment) source(m message) *mediaSource {
	if !validID(a.ID) || a.Size < 0 {
		return nil
	}
	for _, raw := range []string{a.URL, a.ProxyURL} {
		u := parseMediaURL(raw)
		if u == nil || attachmentID(u, m) != a.ID {
			continue
		}
		name := cmp.Or(a.Title, a.Filename, path.Base(u.Path))
		kind, mediaType := attachmentType(name, a.ContentType)
		return newMediaSource(u, "a:"+a.ID, core.Media{
			Kind: kind, Name: name, MIME: mediaType, Size: a.Size,
			Animated: mediaType == "image/gif" || mediaType == "image/apng",
		})
	}
	return nil
}

func attachmentType(name, contentType string) (string, string) {
	mediaType, _, _ := mime.ParseMediaType(contentType)
	if mediaType == "" || mediaType == "application/octet-stream" || mediaType == "binary/octet-stream" {
		switch ext := strings.ToLower(path.Ext(name)); ext {
		case ".apng":
			mediaType = "image/apng"
		case ".ogg", ".opus":
			mediaType = "audio/ogg"
		case ".m4a":
			mediaType = "audio/mp4"
		default:
			mediaType, _, _ = mime.ParseMediaType(mime.TypeByExtension(ext))
		}
	}
	if mediaType == "" {
		mediaType = "application/octet-stream"
	}
	kind, _, _ := strings.Cut(mediaType, "/")
	switch kind {
	case "audio", "video":
		return kind, mediaType
	case "image":
		if mediaType != "image/svg+xml" {
			return kind, mediaType
		}
	}
	return "document", mediaType
}

func (s sticker) source() *mediaSource {
	if !validID(s.ID) {
		return nil
	}
	var mediaType, ext string
	host := discordCDN
	switch s.Format {
	case 1:
		mediaType, ext = "image/png", ".png"
	case 2:
		mediaType, ext = "image/apng", ".png"
	case 3:
		mediaType, ext = "application/json", ".json"
	case 4:
		mediaType, ext = "image/gif", ".gif"
		host = discordProxy
	default:
		return nil
	}
	name := strings.TrimSpace(s.Name)
	if name == "" {
		name = "Sticker"
	}
	if !strings.EqualFold(path.Ext(name), ext) {
		name += ext
	}
	u := &url.URL{Scheme: "https", Host: host, Path: "/stickers/" + s.ID + ext}
	return newMediaSource(u, "s:"+strconv.Itoa(s.Format)+":"+s.ID, core.Media{
		Kind: "sticker", Name: name, MIME: mediaType, Animated: s.Format != 1,
	})
}

func nativeStickerID(media *core.Media) string {
	if media == nil || media.Kind != "sticker" || len(media.Ref) > 24 {
		return ""
	}
	for _, prefix := range []string{"s:1:", "s:2:", "s:3:", "s:4:"} {
		if id, found := strings.CutPrefix(string(media.Ref), prefix); found && validID(id) {
			return id
		}
	}
	return ""
}

func (e embed) source(m message) *mediaSource {
	if e.Type != "gifv" && e.Type != "image" {
		return nil
	}
	for _, asset := range []embedAsset{e.Video, e.Image, e.Thumbnail} {
		u := parseMediaURL(asset.ProxyURL)
		if u == nil || (!externalProxyPath(u) && (u.Host != discordProxy || attachmentID(u, m) == "")) {
			continue
		}
		name := path.Base(u.Path)
		ext := strings.ToLower(path.Ext(name))
		if ext == "" {
			// Some proxy origins use /mp4 or /gif as the last path segment.
			ext = "." + strings.ToLower(name)
			name = "GIF" + ext
		}
		if e.Type == "image" && ext != ".gif" {
			continue
		}
		kind, mediaType := "video", "video/mp4"
		switch ext {
		case ".mp4", ".m4v":
		case ".webm":
			mediaType = "video/webm"
		case ".mov":
			mediaType = "video/quicktime"
		case ".gif":
			kind, mediaType = "image", "image/gif"
		default:
			continue
		}
		// The path identifies the rendition across CDN shards and query signatures.
		key := sha256.Sum256([]byte(u.Path))
		return newMediaSource(u, "g:"+hex.EncodeToString(key[:]), core.Media{
			Kind: kind, Name: name, MIME: mediaType, Animated: true,
		})
	}
	return nil
}

func parseMediaURL(raw string) *url.URL {
	if len(raw) > maxMediaURL || strings.Contains(raw, "#") {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" {
		return nil
	}
	switch u.Host {
	case discordCDN, discordProxy, "images-ext-1.discordapp.net", "images-ext-2.discordapp.net":
	default:
		return nil
	}
	if path.Clean(u.Path) != u.Path || strings.Count(u.EscapedPath(), "/") != strings.Count(u.Path, "/") ||
		strings.ContainsAny(u.Path, "\\%") || strings.ContainsFunc(u.Path, unicode.IsControl) {
		return nil
	}
	return u
}

func attachmentID(u *url.URL, m message) string {
	if (u.Host != discordCDN && u.Host != discordProxy) || !validID(m.ChannelID) {
		return ""
	}
	rest, found := strings.CutPrefix(u.Path, "/attachments/"+m.ChannelID+"/")
	if !found {
		return ""
	}
	parts := strings.Split(rest, "/")
	if len(parts) == 3 && parts[0] == m.ID && validID(m.ID) {
		parts = parts[1:]
	}
	if len(parts) != 2 || !validID(parts[0]) || parts[1] == "" {
		return ""
	}
	return parts[0]
}

func externalProxyPath(u *url.URL) bool {
	switch u.Host {
	case discordProxy, "images-ext-1.discordapp.net", "images-ext-2.discordapp.net":
	default:
		return false
	}
	rest, found := strings.CutPrefix(u.Path, "/external/")
	if !found {
		return false
	}
	parts := strings.SplitN(rest, "/", 4)
	if len(parts) != 4 || parts[1] != "https" || !strings.Contains(parts[2], ".") || parts[3] == "" {
		return false
	}
	if strings.ContainsFunc(strings.ToLower(parts[2]), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '-')
	}) {
		return false
	}
	token, err := base64.RawURLEncoding.DecodeString(parts[0])
	return err == nil && len(token) == sha256.Size
}

func (p *Provider) DownloadMedia(ctx context.Context, msg core.Message) ([]byte, error) {
	if !validID(msg.ChatID) || !validID(msg.ID) || msg.Media == nil || len(msg.Media.Ref) == 0 ||
		len(msg.Media.Ref) > 2+2*sha256.Size || msg.Media.Size > core.MaxMediaBytes || msg.Media.Size < 0 {
		return nil, errUnavailable
	}
	var data []byte
	err := p.withFriendRead(ctx, msg.ChatID, func(ctx context.Context, s *session) error {
		// Reading the exact message obtains a fresh signed attachment URL.
		source, err := p.freshMedia(ctx, s, msg)
		if err != nil {
			return err
		}
		data, err = p.api.downloadMediaBytes(ctx, source.url)
		if errors.Is(err, errMediaLease) && strings.HasPrefix(source.url.Path, "/attachments/") {
			refreshed, refreshErr := p.freshMedia(ctx, s, msg)
			if refreshErr != nil {
				return refreshErr
			}
			if refreshed.url.String() != source.url.String() {
				data, err = p.api.downloadMediaBytes(ctx, refreshed.url)
			}
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (p *Provider) freshMedia(ctx context.Context, s *session, msg core.Message) (*mediaSource, error) {
	m, err := p.fetchMessage(ctx, s, msg.ChatID, msg.ID)
	if err != nil {
		return nil, err
	}
	if msg.SenderID != "" && m.Author.ID != msg.SenderID {
		return nil, errUnavailable
	}
	source := m.primaryMedia()
	if source == nil || !bytes.Equal(source.media.Ref, msg.Media.Ref) || source.media.Kind != msg.Media.Kind ||
		source.media.MIME != msg.Media.MIME || source.media.Size > core.MaxMediaBytes {
		return nil, errUnavailable
	}
	if !p.allowedSession(s, msg.ChatID) {
		return nil, errNoFriend
	}
	return source, nil
}

var errMediaLease = errors.New("Allegato Discord scaduto o non disponibile.")

func (a apiClient) downloadMediaBytes(ctx context.Context, u *url.URL) ([]byte, error) {
	client := &http.Client{
		Transport:     a.http.Transport,
		Timeout:       2 * time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errUnavailable
	}
	res, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errUnavailable
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		return nil, errMediaLease
	case http.StatusOK:
	default:
		return nil, errUnavailable
	}
	if res.ContentLength > core.MaxMediaBytes {
		return nil, errUnavailable
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, core.MaxMediaBytes+1))
	if err != nil || len(data) == 0 || len(data) > core.MaxMediaBytes {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errUnavailable
	}
	return data, nil
}
