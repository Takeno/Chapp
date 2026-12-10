// Package discord is a local, unofficial client for existing one-to-one DMs.
package discord

import (
	"cmp"
	"slices"
	"strconv"
	"time"

	"chapp/core"
)

// Decode only the fields needed to authorize and display a DM. A personal
// Gateway session also receives unrelated events, which must never reach SQLite.
type user struct {
	Avatar        string
	Discriminator string
	ID            string
	Username      string
	GlobalName    string `json:"global_name"`
	Bot           bool
}

type relation struct {
	ID       string
	UserID   string `json:"user_id"`
	User     user
	Nickname string
	Type     int
}

type channel struct {
	ID           string
	Type         int
	GuildID      string   `json:"guild_id"`
	RecipientIDs []string `json:"recipient_ids"`
	Recipients   []user
	Last         string `json:"last_message_id"`
}

type roster struct {
	RequiredAction string `json:"required_action"`
	AuthToken      string `json:"auth_token"`
	User           user
	Users          []user
	Relationships  []relation
	Channels       []channel `json:"private_channels"`
}

type direct struct {
	peer, name string
	last       uint64
}

type directory struct {
	self     string
	friends  map[string]string
	channels map[string]direct
	avatars  map[string]string
}

func validID(s string) bool {
	n, err := strconv.ParseUint(s, 10, 64)
	return err == nil && n > 0 && strconv.FormatUint(n, 10) == s
}

func (r roster) directory() *directory {
	d := &directory{self: r.User.ID, friends: make(map[string]string), channels: make(map[string]direct), avatars: make(map[string]string)}
	for _, rel := range r.Relationships {
		d.relationship(rel)
	}
	for _, u := range r.Users {
		d.rememberAvatar(u)
		if name, friend := d.friends[u.ID]; friend && name == "" {
			d.friends[u.ID] = cmp.Or(u.GlobalName, u.Username)
		}
	}
	for _, c := range r.Channels {
		d.channel(c)
	}
	return d
}

func (r relation) id() string { return cmp.Or(r.ID, r.UserID, r.User.ID) }

func (r relation) confirmed() bool {
	id := r.id()
	return validID(id) && r.Type == 1 && !r.User.Bot && (r.User.ID == "" || r.User.ID == id) && (r.UserID == "" || r.UserID == id)
}

func (d *directory) relationship(r relation) {
	id := r.id()
	if id == d.self || !r.confirmed() {
		delete(d.friends, id)
		delete(d.avatars, id)
		return
	}
	d.friends[id] = cmp.Or(r.Nickname, r.User.GlobalName, r.User.Username, d.friends[id])
	r.User.ID = id
	d.rememberAvatar(r.User)
}

func (d *directory) channel(c channel) {
	delete(d.channels, c.ID)
	if c.Type != 1 || !validID(c.ID) || c.GuildID != "" || len(c.RecipientIDs) > 1 || len(c.Recipients) > 1 {
		return
	}
	var u user
	if len(c.Recipients) == 1 {
		u = c.Recipients[0]
		if !validID(u.ID) || u.Bot {
			return
		}
	}
	if len(c.RecipientIDs) == 1 {
		if u.ID != "" && u.ID != c.RecipientIDs[0] {
			return
		}
		u.ID = c.RecipientIDs[0]
	}
	if !validID(u.ID) || u.ID == d.self {
		return
	}
	d.rememberAvatar(u)
	last, _ := strconv.ParseUint(c.Last, 10, 64)
	d.channels[c.ID] = direct{u.ID, cmp.Or(u.GlobalName, u.Username), last}
}

func (d *directory) peer(id string) string {
	c, ok := d.channels[id]
	if _, friend := d.friends[c.peer]; ok && friend {
		return c.peer
	}
	return ""
}

func (d *directory) chat(id string) core.Chat {
	c := d.channels[id]
	return core.Chat{ID: id, Title: cmp.Or(d.friends[c.peer], c.name, c.peer)}
}

func (d *directory) chats() []core.Chat {
	var chats []core.Chat
	for id := range d.channels {
		if d.peer(id) != "" {
			chats = append(chats, d.chat(id))
		}
	}
	slices.SortFunc(chats, func(a, b core.Chat) int { return cmp.Compare(d.channels[b.ID].last, d.channels[a.ID].last) })
	return chats
}

type message struct {
	Attachments []attachment
	Stickers    []sticker `json:"sticker_items"`
	Embeds      []embed
	Reactions   []reaction
	ID          string
	ChannelID   string `json:"channel_id"`
	GuildID     string `json:"guild_id"`
	Author      user
	Content     string
	Timestamp   time.Time
	Edited      *time.Time `json:"edited_timestamp"`
	Reference   *message   `json:"referenced_message"`
	Type        int
}

func (d *directory) accepts(m message) bool {
	peer := d.peer(m.ChannelID)
	return peer != "" && validID(m.ID) && m.GuildID == "" && !m.Author.Bot && (m.Author.ID == peer || m.Author.ID == d.self)
}

func (d *directory) convert(m message) (core.Message, bool) {
	if !d.accepts(m) || (m.Type != 0 && m.Type != 19) {
		return core.Message{}, false
	}
	id, _ := strconv.ParseUint(m.ID, 10, 64)
	if m.Timestamp.IsZero() {
		m.Timestamp = time.UnixMilli(int64(id>>22) + 1420070400000)
	}
	msg := core.Message{ID: m.ID, ChatID: m.ChannelID, SenderID: m.Author.ID,
		Outgoing: m.Author.ID == d.self, Time: m.Timestamp.Unix(), Sequence: int(id), Text: m.Content, Edited: m.Edited != nil}
	if msg.Outgoing {
		msg.Sender = "Tu"
	} else {
		msg.Sender = d.chat(m.ChannelID).Title
	}
	msg.Media = m.media()
	if msg.Text == "" && msg.Media == nil {
		msg.Unsupported = &core.UnsupportedMessage{Kind: "discord:non-text"}
	}
	if q := m.Reference; q != nil && q.ChannelID == m.ChannelID && d.accepts(*q) {
		sender := d.chat(q.ChannelID).Title
		if q.Author.ID == d.self {
			sender = "Tu"
		}
		msg.ReplyTo = &core.Quote{ID: q.ID, Sender: sender, SenderID: q.Author.ID, Text: q.Content}
	}
	return msg, true
}
