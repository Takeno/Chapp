package discord

import (
	"context"
	"encoding/hex"
	"io"
	"net/http"
	"strconv"
	"strings"

	"chapp/core"
)

var _ core.AvatarProvider = (*Provider)(nil)

func (u user) avatarURL() string {
	const cdn = "https://cdn.discordapp.com/"
	if !validID(u.ID) {
		return ""
	}
	if u.Avatar != "" {
		hash := strings.TrimPrefix(u.Avatar, "a_")
		if len(hash) != 32 {
			return ""
		}
		if _, err := hex.DecodeString(hash); err != nil {
			return ""
		}
		return cdn + "avatars/" + u.ID + "/" + u.Avatar + ".png?size=128"
	}
	n, _ := strconv.ParseUint(u.ID, 10, 64)
	index := (n >> 22) % 6
	if tag, err := strconv.ParseUint(u.Discriminator, 10, 16); err == nil && tag != 0 {
		index = tag % 5
	}
	return cdn + "embed/avatars/" + strconv.FormatUint(index, 10) + ".png"
}

func (d *directory) rememberAvatar(u user) {
	if _, friend := d.friends[u.ID]; !friend || u.Bot {
		return
	}
	if u.Avatar != "" || d.avatars[u.ID] == "" {
		d.avatars[u.ID] = u.avatarURL()
	}
}

// The sidebar, header and message bubbles share the DM's cache key.
func (p *Provider) Avatar(ctx context.Context, id string) ([]byte, error) {
	var image []byte
	err := p.withFriendRead(ctx, id, func(op context.Context, s *session) error {
		p.mu.RLock()
		url := s.dir.avatars[s.dir.peer(id)]
		p.mu.RUnlock()
		if url == "" {
			return nil
		}
		req, err := http.NewRequestWithContext(op, http.MethodGet, url, nil)
		if err != nil {
			return errUnavailable
		}
		res, err := p.api.http.Do(req)
		if err != nil {
			return errUnavailable
		}
		defer res.Body.Close()
		if res.StatusCode == http.StatusNotFound {
			return nil
		}
		if res.StatusCode != http.StatusOK {
			return errUnavailable
		}
		const limit = 512 << 10
		image, err = io.ReadAll(io.LimitReader(res.Body, limit+1))
		if err != nil || len(image) > limit || http.DetectContentType(image) != "image/png" {
			return errUnavailable
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return image, nil
}
