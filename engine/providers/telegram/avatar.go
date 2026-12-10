package telegram

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"

	"chapp/core"
	"github.com/gotd/td/telegram/peers"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

var _ core.AvatarProvider = (*Provider)(nil)

const (
	maxAvatarBytes = 512 * 1024
	maxAvatarHints = 1024
)

func (p *Provider) Avatar(ctx context.Context, chatID string) ([]byte, error) {
	conn, input, err := p.connectedPeer(ctx, chatID)
	if conn == nil {
		return nil, err
	}
	var loc *tg.InputPeerPhotoFileLocation
	if err == nil {
		loc, err = conn.avatarLocation(ctx, input)
	}
	if err != nil {
		if cancelErr := ctx.Err(); cancelErr != nil {
			return nil, cancelErr
		}
		loc = conn.avatarHint(chatID)
		if loc == nil {
			if avatarUnavailable(err) {
				return nil, nil
			}
			return nil, err
		}
	}
	if loc == nil {
		return nil, nil
	}
	var avatar avatarBuffer
	if _, err := conn.client.Client().Download(loc).Stream(ctx, &avatar); err != nil {
		if avatarUnavailable(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("Download della foto Telegram: %w", err)
	}
	return avatar.data.Bytes(), nil
}

func avatarUnavailable(err error) bool {
	var missing *peers.PeerNotFoundError
	return errors.As(err, &missing) || tgerr.Is(err,
		tg.ErrUserIDInvalid, tg.ErrInputUserDeactivated, tg.ErrUserPrivacyRestricted,
		tg.ErrChatIDInvalid, tg.ErrChannelInvalid, tg.ErrChannelPrivate, tg.ErrPeerIDInvalid,
		tg.ErrFileIDInvalid, tg.ErrPhotoIDInvalid,
	)
}

func (c *connection) avatarLocation(ctx context.Context, input tg.InputPeerClass) (*tg.InputPeerPhotoFileLocation, error) {
	peer, err := c.client.Peers().FromInputPeer(ctx, input)
	if err != nil {
		return nil, fmt.Errorf("Foto della conversazione Telegram: %w", err)
	}
	id := profilePhotoID(peer)
	if id == 0 {
		return nil, nil
	}
	return &tg.InputPeerPhotoFileLocation{Peer: input, PhotoID: id}, nil
}

func profilePhotoID(peer peers.Peer) int64 {
	var chatPhoto tg.ChatPhotoClass
	switch peer := peer.(type) {
	case peers.User:
		if photo, ok := peer.Raw().Photo.(*tg.UserProfilePhoto); ok {
			return photo.PhotoID
		}
	case peers.Chat:
		chatPhoto = peer.Raw().Photo
	case peers.Channel:
		chatPhoto = peer.Raw().Photo
	}
	if photo, ok := chatPhoto.(*tg.ChatPhoto); ok {
		return photo.PhotoID
	}
	return 0
}

type avatarHint struct {
	location tg.InputPeerPhotoFileLocation
	expires  time.Time
}

// Min access hashes can open profile photos, but cannot be used for normal peer RPCs.
func (c *connection) rememberAvatarHint(entities tg.Entities, native tg.PeerClass) {
	var loc *tg.InputPeerPhotoFileLocation
	switch native := native.(type) {
	case *tg.PeerUser:
		if user := entities.Users[native.UserID]; user != nil && user.Min && user.AccessHash != 0 {
			if photo, ok := user.Photo.(*tg.UserProfilePhoto); ok && photo.PhotoID != 0 {
				loc = &tg.InputPeerPhotoFileLocation{Peer: user.AsInputPeer(), PhotoID: photo.PhotoID}
			}
		}
	case *tg.PeerChannel:
		if channel := entities.Channels[native.ChannelID]; channel != nil && channel.Min && channel.AccessHash != 0 {
			if photo, ok := channel.Photo.(*tg.ChatPhoto); ok && photo.PhotoID != 0 {
				loc = &tg.InputPeerPhotoFileLocation{Peer: channel.AsInputPeer(), PhotoID: photo.PhotoID}
			}
		}
	}
	if loc == nil {
		return
	}
	id := chatID(native)
	c.avatarMu.Lock()
	defer c.avatarMu.Unlock()
	if c.avatarHints == nil {
		c.avatarHints = make(map[string]avatarHint)
	}
	if _, exists := c.avatarHints[id]; !exists && len(c.avatarHints) >= maxAvatarHints {
		for old := range c.avatarHints {
			delete(c.avatarHints, old)
			break
		}
	}
	c.avatarHints[id] = avatarHint{location: *loc, expires: time.Now().Add(30 * time.Minute)}
}

func (c *connection) avatarHint(id string) *tg.InputPeerPhotoFileLocation {
	c.avatarMu.Lock()
	defer c.avatarMu.Unlock()
	hint := c.avatarHints[id]
	if hint.expires.Before(time.Now()) {
		delete(c.avatarHints, id)
		return nil
	}
	return &hint.location
}

type avatarBuffer struct {
	data bytes.Buffer
}

func (b *avatarBuffer) Write(part []byte) (int, error) {
	if len(part) > maxAvatarBytes-b.data.Len() {
		return 0, errors.New("La foto Telegram supera il limite consentito")
	}
	return b.data.Write(part)
}
