package telegram

import (
	"context"
	"math"
	"strconv"
	"time"

	"chapp/core"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

const readDateInterval = 250 * time.Millisecond

type outboxRead struct {
	peer    tg.PeerUser
	id      int
	history bool
}

func (r outboxRead) event(date int64) core.OutgoingRead {
	return core.OutgoingRead{ChatID: chatID(&r.peer), MessageIDs: []string{strconv.Itoa(r.id)}, ReadAt: date}
}

func (c *connection) registerOutboxReads(dispatcher tg.UpdateDispatcher) {
	c.outboxReads = make(chan outboxRead, 128)
	dispatcher.OnReadHistoryOutbox(func(_ context.Context, _ tg.Entities, update *tg.UpdateReadHistoryOutbox) error {
		c.queueOutboxRead(update.Peer, update.MaxID, false)
		return nil
	})
}

func (c *connection) queueOutboxRead(peer tg.PeerClass, id int, history bool) {
	user, ok := peer.(*tg.PeerUser)
	if !ok || user == nil || user.UserID <= 0 || user.UserID == c.client.ID() || id <= 0 || id > math.MaxInt32 {
		return
	}
	read := outboxRead{peer: *user, id: id, history: history}
	// History is already bounded by syncRecent. Show its known read state
	// immediately while exact dates are fetched one at a time.
	if history {
		receipt := read.event(-1)
		c.publish(core.Event{Read: &receipt})
	}
	select {
	case c.outboxReads <- read:
	default:
		if !history {
			receipt := read.event(-1)
			c.publish(core.Event{Read: &receipt})
		}
	}
}

func (c *connection) runOutboxReads(ctx context.Context, emit func(core.OutgoingRead)) {
	latest := make(map[int64]int)
	policy := outboxReadPolicy{privatePeers: make(map[int64]bool)}
	for {
		select {
		case <-ctx.Done():
			return
		case read := <-c.outboxReads:
			if read.id <= latest[read.peer.UserID] {
				continue
			}
			latest[read.peer.UserID] = read.id
			date := c.outboxReadDate(ctx, &policy, read)
			if ctx.Err() == nil && (!read.history || date > 0) {
				emit(read.event(date))
			}
		}
	}
}

type outboxReadPolicy struct {
	privatePeers map[int64]bool
	private      bool
	nextRequest  time.Time
	floodUntil   time.Time
}

func (c *connection) outboxReadDate(ctx context.Context, policy *outboxReadPolicy, read outboxRead) int64 {
	const unknown = -1
	if ctx.Err() != nil || policy.private || policy.privatePeers[read.peer.UserID] || time.Now().Before(policy.floodUntil) {
		return unknown
	}
	if wait := time.Until(policy.nextRequest); wait > 0 {
		select {
		case <-ctx.Done():
			return unknown
		case <-time.After(wait):
		}
	}
	requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	policy.nextRequest = time.Now().Add(readDateInterval)
	peer, err := c.inputPeer(requestCtx, &read.peer)
	if err != nil {
		policy.noteError(read.peer.UserID, err)
		return unknown
	}
	result, err := c.client.API().MessagesGetOutboxReadDate(requestCtx, &tg.MessagesGetOutboxReadDateRequest{Peer: peer, MsgID: read.id})
	if err != nil {
		policy.noteError(read.peer.UserID, err)
		return unknown
	}
	if result.Date <= 0 {
		return unknown
	}
	return int64(result.Date)
}

func (p *outboxReadPolicy) noteError(peer int64, err error) {
	if delay, ok := tgerr.AsFloodWait(err); ok {
		p.floodUntil = time.Now().Add(delay + time.Second)
	}
	if tg.IsYourPrivacyRestricted(err) {
		p.private = true
	}
	if tg.IsUserPrivacyRestricted(err) {
		p.privatePeers[peer] = true
	}
}
