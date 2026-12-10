package whatsapp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"chapp/core"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

const (
	maxAvatarBytes     = 512 << 10
	maxAvatarDimension = 1024
	avatarTimeout      = 8 * time.Second
)

var (
	_                core.AvatarProvider = (*Provider)(nil)
	avatarHTTPClient                     = newAvatarHTTPClient()
	errAvatarURL                         = errors.New("indirizzo della foto WhatsApp non valido")
)

func (p *Provider) Avatar(ctx context.Context, chatID string) ([]byte, error) {
	chat, err := parseAvatarTarget(chatID)
	if err != nil {
		return nil, err
	}
	session, err := p.connectedSession(ctx)
	if err != nil {
		return nil, err
	}
	ctx, cancelSession := session.requestContext(ctx)
	defer cancelSession()
	ctx, cancelTimeout := context.WithTimeout(ctx, avatarTimeout)
	defer cancelTimeout()

	chat = session.preferredChat(ctx, chat)
	// Preview requests the thumbnail. Community parents use a different WhatsApp IQ.
	// https://pkg.go.dev/go.mau.fi/whatsmeow#Client.GetProfilePictureInfo
	params := whatsmeow.GetProfilePictureParams{Preview: true}
	info, err := session.client.GetProfilePictureInfo(ctx, chat, &params)
	if chat.Server == types.GroupServer && errors.Is(err, whatsmeow.ErrProfilePictureUnauthorized) {
		if group, groupErr := session.client.GetGroupInfo(ctx, chat); groupErr == nil && group != nil && group.IsParent {
			params.IsCommunity = true
			info, err = session.client.GetProfilePictureInfo(ctx, chat, &params)
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if errors.Is(err, whatsmeow.ErrProfilePictureNotSet) || errors.Is(err, whatsmeow.ErrProfilePictureUnauthorized) || errors.Is(err, whatsmeow.ErrIQForbidden) {
		return nil, nil
	}
	if info == nil || info.URL == "" {
		if err != nil {
			return nil, errors.New("ricerca della foto WhatsApp non riuscita")
		}
		return nil, nil
	}
	// The SDK may return the URL along with an error for an unrelated picture attribute.
	return downloadAvatar(ctx, avatarHTTPClient, info.URL)
}

func parseAvatarTarget(peerID string) (types.JID, error) {
	jid, err := types.ParseJID(peerID)
	if err != nil || jid.String() != peerID || (jid.Server == types.GroupServer && jid != jid.ToNonAD()) {
		return types.EmptyJID, errors.New("profilo WhatsApp non valido")
	}
	switch jid.Server {
	case types.HostedServer:
		jid.Server = types.DefaultUserServer
	case types.HostedLIDServer:
		jid.Server = types.HiddenUserServer
	}
	if !supportedChat(jid) {
		return types.EmptyJID, errors.New("profilo WhatsApp non valido")
	}
	return jid.ToNonAD(), nil
}

func newAvatarHTTPClient() *http.Client {
	return &http.Client{
		Timeout: avatarTimeout,
		Transport: &http.Transport{
			ForceAttemptHTTP2:      true,
			DisableCompression:     true,
			IdleConnTimeout:        30 * time.Second,
			MaxResponseHeaderBytes: 64 << 10,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > 2 || !validWhatsAppCDNURL(req.URL) {
				return errAvatarURL
			}
			req.Header.Del("Referer")
			return nil
		},
	}
}

func validWhatsAppCDNURL(u *url.URL) bool {
	if u.Scheme != "https" || u.User != nil || u.Opaque != "" || u.Fragment != "" || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return strings.HasSuffix(host, ".whatsapp.net") ||
		(strings.HasPrefix(host, "whatsapp-cdn-") && strings.HasSuffix(host, ".fbcdn.net"))
}

func downloadAvatar(ctx context.Context, client *http.Client, address string) ([]byte, error) {
	u, err := url.Parse(address)
	if err != nil || !validWhatsAppCDNURL(u) {
		return nil, errAvatarURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errAvatarURL
	}
	req.Header.Set("Accept", "image/jpeg, image/png")
	resp, err := client.Do(req)
	if err != nil {
		// HTTP errors can echo the original signed picture URL or a redirect URL.
		for _, cause := range []error{context.Canceled, context.DeadlineExceeded, errAvatarURL} {
			if errors.Is(err, cause) {
				return nil, cause
			}
		}
		return nil, errors.New("download della foto WhatsApp non riuscito")
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNoContent, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusGone:
		return nil, nil
	case http.StatusOK:
	default:
		return nil, fmt.Errorf("download della foto WhatsApp non riuscito (HTTP %d)", resp.StatusCode)
	}
	if resp.ContentLength > maxAvatarBytes {
		return nil, errors.New("foto WhatsApp troppo grande")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAvatarBytes+1))
	if err != nil {
		return nil, fmt.Errorf("lettura della foto WhatsApp: %w", err)
	}
	if len(data) > maxAvatarBytes {
		return nil, errors.New("foto WhatsApp troppo grande")
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "jpeg" && format != "png") || config.Width < 1 || config.Height < 1 || config.Width > maxAvatarDimension || config.Height > maxAvatarDimension {
		return nil, errors.New("formato o dimensioni della foto WhatsApp non validi")
	}
	return data, nil
}
