// Package core defines the network-independent contract and the local inbox.
package core

import (
	"context"
	"time"
)

type Chat struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// A quote is one level deep. Its ID is scoped to the same provider and chat.
type Quote struct {
	ID       string `json:"id"`
	Sender   string `json:"sender"`
	Text     string `json:"text"`
	SenderID string `json:"-"`
}

type Message struct {
	Unsupported *UnsupportedMessage `json:"unsupported,omitempty"`
	Reactions   []Reaction          `json:"reactions,omitempty"`
	Media       *Media              `json:"media,omitempty"`
	ReplyTo     *Quote              `json:"replyTo,omitempty"`
	Sequence    int                 `json:"-"` // Optional native tie-breaker for messages in the same second.
	// The UI uses AvatarID as an opaque peer key. Receipt routing stays in the engine.
	SenderID     string `json:"-"`
	NativeChatID string `json:"-"`
	AvatarID     string `json:"avatarID,omitempty"`
	ID           string `json:"id"`
	ChatID       string `json:"chatID"`
	Sender       string `json:"sender"`
	Text         string `json:"text"`
	Time         int64  `json:"time"` // Unix seconds
	Outgoing     bool   `json:"outgoing"`
	Edited       bool   `json:"edited,omitempty"`
	LastSent     bool   `json:"lastSent,omitempty"`
	LastReadAt   int64  `json:"lastReadAt,omitempty"`
}

// UnsupportedMessage preserves the native type and optional serialized content.
// Payload stays in the local store and is excluded from IPC.
type UnsupportedMessage struct {
	Kind    string `json:"kind"`
	Payload []byte `json:"-"`
}

const MaxMediaBytes = 32 << 20

// Media describes a single attachment. Text holds the optional caption.
// Ref is private, provider-specific download information. Never expose it via IPC.
type Media struct {
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	MIME        string `json:"mime"`
	Size        int64  `json:"size"`
	Animated    bool   `json:"animated,omitempty"`
	Ref         []byte `json:"-"`
	Provisional bool   `json:"-"`                 // A send acknowledgement without a definitive download reference.
	Version     string `json:"version,omitempty"` // Identifies a replacement without disclosing the native handle.
}

type MediaProvider interface {
	SendMedia(ctx context.Context, chatID, caption string, media Media, data []byte, replyTo *Message) (Message, error)
	DownloadMedia(ctx context.Context, message Message) ([]byte, error)
}

// OutgoingRead is a peer's confirmation of our own messages. It is independent
// of MarkRead (our local read horizon). IDs are scoped to the conversation.
type OutgoingRead struct {
	ChatID     string
	MessageIDs []string
	ReadAt     int64 // Unix seconds, or -1 when the service withholds the time.
}

type Typing struct {
	ChatID   string
	SenderID string
	Sender   string
	Active   bool
}

type Status struct {
	State     string `json:"state"`
	Detail    string `json:"detail"`
	Challenge string `json:"challenge"`
}

// MuteUpdate carries the provider's chat notification setting. Until is Unix
// seconds, 0 to clear the mute, or -1 to mute indefinitely.
type MuteUpdate struct {
	ChatID string
	Until  int64
}

type Event struct {
	AccountID string // authenticated native identity, emitted before live chat data
	Provider  string
	Chat      *Chat
	Message   *Message
	Reactions []ReactionUpdate
	Read      *OutgoingRead
	Typing    *Typing
	Mute      *MuteUpdate
	Status    *Status
	EditOnly  bool // Apply a native edit only if the original is already cached.
	History   bool // backfilled messages do not increase the local unread count
}

// Provider is the complete messaging contract for every registered network.
// Run publishes incoming typing starts and stops through Event.Typing, using
// the same ChatID and SenderID as incoming messages. Emit AccountID before
// live data and "ready" whenever the account can resume queued reads.
// The other methods may run concurrently with Run and must honor ctx.
type Provider interface {
	TypingProvider
	ReadProvider
	ReactionProvider
	MuteProvider
	Run(ctx context.Context, emit func(Event)) error
	Send(ctx context.Context, chatID, text string, replyTo *Message) (Message, error)
	Edit(ctx context.Context, original Message, text string) error
	Auth(ctx context.Context, value string) error
}

// MuteProvider synchronizes chat notification settings with the service.
// Return nil only after the service accepts the setting.
type MuteProvider interface {
	SetMute(ctx context.Context, chatID string, until int64) error
}

// HistoryRequester schedules a bounded, asynchronous refresh on opening a chat.
// Repeated requests for the same conversation should be coalesced.
type HistoryRequester interface{ RequestHistory(chatID string) }

// CachedChatReceiver supplies the provider's cached chat IDs before Run.
// The provider can reconcile them after emitting the authenticated AccountID.
type CachedChatReceiver interface {
	SetCachedChats(chatIDs []string)
}

// Reaction is the public, account-relative rollup of one emoji on a message.
type Reaction struct {
	Emoji string `json:"emoji"`
	Count int    `json:"count"`
	Mine  bool   `json:"mine"`
}

// ReactionUpdate is scoped to the provider that emitted the event. A non-nil
// Summary replaces the counts (an empty slice clears them). KeepMine means
// the service supplied totals but omitted the current account's selection.
// Otherwise this is one participant's replacement, or removal if Emoji is "".
// ActorID is private. All of our linked devices use the same Mine slot.
type ReactionUpdate struct {
	ChatID, MessageID string
	Summary           []Reaction
	KeepMine          bool
	AsOf              time.Time // Start of a snapshot request. Never roll back a concurrent live update.
	StageEarly        bool      // Retain a live snapshot until the corresponding message is available.
	ActorID, Emoji    string
	ActorAlias        string // Optional prior identifier for the same participant.
	Mine              bool
	TimestampMS       int64
}

type ReactionProvider interface {
	// SetReaction replaces our selection, or removes it for an empty emoji.
	// Return a native update when available. A nil update on success confirms
	// the requested selection without a new server-side summary.
	SetReaction(ctx context.Context, original Message, emoji string) (*ReactionUpdate, error)
}

// ReactionToggleProvider adds or removes a single emoji without altering the
// current account's other selections. Success includes a complete native summary.
type ReactionToggleProvider interface {
	ToggleReaction(ctx context.Context, original Message, emoji string, remove bool) (*ReactionUpdate, error)
}

// ReactionRefresher is implemented by services whose push notifications only
// cover a subset of messages. The result arrives through normal reaction events.
type ReactionRefresher interface {
	RefreshReactions(ctx context.Context, chatID string, messageIDs []string) error
}

// AvatarProvider returns a small profile image, or nil if unavailable to this account.
type AvatarProvider interface {
	Avatar(ctx context.Context, peerID string) ([]byte, error)
}

// TypingProvider sends transient start/refresh (true) and stop (false)
// signals. The core discards offline signals instead of replaying stale ones.
type TypingProvider interface {
	SetTyping(ctx context.Context, chatID string, active bool) error
}

// ReadProvider synchronizes one chat's incoming messages through the
// visible boundary. Return nil only after the service accepts the read.
// A failed batch is retried in full, so repeated calls must be safe.
type ReadProvider interface {
	MarkRead(ctx context.Context, chatID string, unread []Message) error
}

type ChatRow struct {
	Chat
	Provider        string   `json:"provider"`
	Preview         string   `json:"preview"`
	Time            int64    `json:"time"`
	Unread          int      `json:"unread"`
	MutedUntil      int64    `json:"mutedUntil,omitempty"`
	Pinned          bool     `json:"pinned,omitempty"`
	Typing          []string `json:"typing,omitempty"`
	MessageRevision int64    `json:"messageRevision"`
	NeedsReadSync   bool     `json:"needsReadSync,omitempty"`
	ReadPending     bool     `json:"readPending,omitempty"`
}

type Account struct {
	Provider string `json:"provider"`
	Status
}

type Snapshot struct {
	Mode     string    `json:"mode"`
	Accounts []Account `json:"accounts"`
	Chats    []ChatRow `json:"chats"`
}
