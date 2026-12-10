package core

import (
	"context"
	"errors"
	"log"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type Engine struct {
	Mode            string
	store           *Store
	providers       map[string]Provider
	mu              sync.Mutex
	accounts        map[string]Status
	listeners       map[chan struct{}]struct{}
	incoming        map[chan IncomingMessage]chan struct{}
	wg              sync.WaitGroup
	readWake        map[string]chan struct{}
	avatars         map[string]*avatarLoader
	mediaSlots      chan struct{}
	composers       map[chatKey]map[string]*participant
	foregroundMu    sync.Mutex
	foreground      int
	reacting        map[reactionKey]chan struct{}
	reactionRefresh map[chatKey]time.Time
	muteMu          sync.Mutex
	muteWrites      map[chatKey]*muteWrite
}

func New(mode string, store *Store, providers map[string]Provider) *Engine {
	e := &Engine{
		Mode: mode, store: store, providers: providers,
		accounts: make(map[string]Status), listeners: make(map[chan struct{}]struct{}),
		incoming:        make(map[chan IncomingMessage]chan struct{}),
		readWake:        make(map[string]chan struct{}),
		avatars:         make(map[string]*avatarLoader),
		mediaSlots:      make(chan struct{}, 2),
		composers:       make(map[chatKey]map[string]*participant),
		reacting:        make(map[reactionKey]chan struct{}),
		reactionRefresh: make(map[chatKey]time.Time),
		muteWrites:      make(map[chatKey]*muteWrite),
	}
	for key, p := range providers {
		if source, ok := p.(AvatarProvider); ok {
			e.avatars[key] = newAvatarLoader(source)
		}
		e.readWake[key] = make(chan struct{}, 1)
		e.accounts[key] = Status{State: "connecting"}
	}
	return e
}

func (e *Engine) Start(ctx context.Context) {
	for name, p := range e.providers {
		e.wg.Go(func() { e.syncReads(ctx, name, p) })
		e.wg.Go(func() {
			session, disconnect := context.WithCancel(ctx)
			defer disconnect()
			var eventMu sync.Mutex
			nativeID := ""
			if receiver, ok := p.(CachedChatReceiver); ok {
				ids, err := e.store.chatIDs(session, name)
				if err != nil {
					if session.Err() == nil {
						e.receive(Event{Provider: name, Status: &Status{State: "error", Detail: "Lettura della cache locale fallita"}})
					}
					return
				}
				receiver.SetCachedChats(ids)
			}
			err := p.Run(session, func(event Event) {
				eventMu.Lock()
				defer eventMu.Unlock()
				if session.Err() != nil {
					return
				}
				event.Provider = name
				if event.AccountID != "" && event.AccountID != nativeID {
					if err := e.store.BindAccount(name, event.AccountID); err != nil {
						e.receive(Event{Provider: name, Status: &Status{State: "error", Detail: err.Error()}})
						disconnect()
						return
					}
					nativeID = event.AccountID
				}
				if event.Status != nil && event.Status.State == "auth" {
					nativeID = ""
				}
				if e.Mode == "live" && nativeID == "" {
					if event.Status == nil || event.Status.State == "ready" {
						return
					}
					event = Event{Provider: name, Status: event.Status}
				}
				e.receive(event)
			})
			if session.Err() != nil {
				return
			}
			if err != nil {
				e.receive(Event{Provider: name, Status: &Status{State: "error", Detail: err.Error()}})
			}
		})
	}
}

func (e *Engine) Wait() {
	e.wg.Wait()
	e.mu.Lock()
	defer e.mu.Unlock()
	for name := range e.providers {
		e.clearTypingLocked(name)
	}
}

func (e *Engine) ready(name string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.accounts[name].State == "ready"
}

func (e *Engine) wakeReads(name string) {
	select {
	case e.readWake[name] <- struct{}{}:
	default:
	}
}

func (e *Engine) notify() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.notifyLocked()
}

func (e *Engine) receive(event Event) {
	var incoming *IncomingMessage
	hasMessageData := event.Chat != nil || event.Message != nil || event.Read != nil
	if hasMessageData || len(event.Reactions) > 0 || event.Mute != nil {
		var err error
		var changed bool
		incoming, changed, err = e.applyProviderEvent(event)
		if err == nil && !hasMessageData && !changed && event.Status == nil && event.Typing == nil {
			return
		}
		if err != nil {
			log.Printf("scrittura cache %s: %v", event.Provider, err)
			event.Status = &Status{State: "error", Detail: "Scrittura della cache locale fallita"}
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if event.Status != nil {
		e.accounts[event.Provider] = *event.Status
		if event.Status.State == "ready" {
			e.wakeReads(event.Provider)
		} else {
			e.clearTypingLocked(event.Provider)
		}
	}
	if m := event.Message; m != nil && !m.Outgoing && !event.History && !event.EditOnly {
		e.typingLocked(event.Provider, Typing{ChatID: m.ChatID, SenderID: m.SenderID})
	}
	if event.Typing != nil && !e.typingLocked(event.Provider, *event.Typing) && event.Status == nil && !hasMessageData && event.Mute == nil && len(event.Reactions) == 0 {
		return
	}
	if incoming != nil {
		e.publishIncomingLocked(*incoming)
	}
	e.notifyLocked()
}

func (e *Engine) notifyLocked() {
	for ch := range e.listeners {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// Subscribe coalesces invalidations. Consumers re-read a fresh snapshot after each signal.
func (e *Engine) Subscribe() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	e.mu.Lock()
	e.listeners[ch] = struct{}{}
	e.mu.Unlock()
	return ch, func() { e.mu.Lock(); delete(e.listeners, ch); e.mu.Unlock() }
}

type Request struct {
	RemoveReaction *bool    `json:"removeReaction,omitempty"`
	ID             string   `json:"id"`
	Method         string   `json:"method"`
	Provider       string   `json:"provider"`
	ChatID         string   `json:"chatID"`
	Text           string   `json:"text"`
	ReplyToID      string   `json:"replyToID,omitempty"`
	MessageID      string   `json:"messageID,omitempty"`
	MessageIDs     []string `json:"messageIDs,omitempty"`
	Emoji          *string  `json:"emoji,omitempty"`
	ThroughID      string   `json:"throughID,omitempty"`
	Active         *bool    `json:"active,omitempty"`
	MutedUntil     *int64   `json:"mutedUntil,omitempty"`
	UploadID       string   `json:"uploadID,omitempty"`
	FileName       string   `json:"fileName,omitempty"`
}

// ChatAccess lets a provider withdraw access to cached conversations when its
// live permissions change. Implementations must be safe for concurrent use.
type ChatAccess interface{ AllowsChat(chatID string) bool }

func allowed(p Provider, id string) bool {
	access, restricted := p.(ChatAccess)
	return !restricted || access.AllowsChat(id)
}

func (e *Engine) Handle(ctx context.Context, req Request) (any, error) {
	if req.Method == "snapshot" {
		chats, err := e.store.Chats()
		if err != nil {
			return nil, err
		}
		chats = slices.DeleteFunc(chats, func(c ChatRow) bool {
			return !allowed(e.providers[c.Provider], c.ID)
		})
		e.mu.Lock()
		e.decorateLocked(chats)
		accounts := make([]Account, 0, len(e.accounts))
		for p, s := range e.accounts {
			accounts = append(accounts, Account{p, s})
		}
		e.mu.Unlock()
		sort.Slice(accounts, func(i, j int) bool { return accounts[i].Provider < accounts[j].Provider })
		return Snapshot{e.Mode, accounts, chats}, nil
	}
	p, ok := e.providers[req.Provider]
	if !ok {
		return nil, errors.New("Rete sconosciuta")
	}
	if req.Method != "auth" && !allowed(p, req.ChatID) {
		return nil, errors.New("Conversazione non disponibile per questo account")
	}
	switch req.Method {
	case "avatar":
		return e.avatar(ctx, req.Provider, req.ChatID)
	case "auth":
		if req.Text == "" {
			return nil, errors.New("Inserisci il valore richiesto")
		}
		return struct{}{}, p.Auth(ctx, req.Text)
	case "messages", "recoverSticker", "media", "prepareMedia", "sendMedia", "sendSticker", "send", "edit", "read", "typing", "react", "refreshReactions", "setMute", "setPinned":
		known, err := e.store.HasChat(req.Provider, req.ChatID)
		if err != nil {
			return nil, err
		}
		if !known {
			return nil, errors.New("Conversazione sconosciuta")
		}
	default:
		return nil, errors.New("Comando sconosciuto")
	}
	switch req.Method {
	case "setMute":
		return struct{}{}, e.setMute(ctx, p, req)
	case "setPinned":
		return struct{}{}, e.setPinned(ctx, req)
	case "recoverSticker":
		return struct{}{}, e.recoverSticker(ctx, p, req)
	case "react":
		return struct{}{}, e.react(ctx, p, req)
	case "refreshReactions":
		return struct{}{}, e.refreshReactions(ctx, p, req)
	case "sendSticker":
		return e.send(ctx, p, req)
	case "media", "prepareMedia", "sendMedia":
		return e.mediaRequest(ctx, p, req)
	case "messages":
		if req.MessageID != "" {
			return e.store.messagesAround(ctx, req.Provider, req.ChatID, req.MessageID)
		}
		if source, ok := p.(HistoryRequester); ok {
			source.RequestHistory(req.ChatID)
		}
		return e.store.Messages(req.Provider, req.ChatID)
	case "typing":
		return struct{}{}, e.setTyping(ctx, req)
	case "read":
		changed, err := e.store.ReadThrough(req.Provider, req.ChatID, req.ThroughID)
		if changed {
			e.notify()
			e.wakeReads(req.Provider)
		}
		return struct{}{}, err
	default:
		if strings.TrimSpace(req.Text) == "" || utf8.RuneCountInString(req.Text) > 4096 {
			return nil, errors.New("Inserisci un messaggio da 1 a 4096 caratteri")
		}
		if !e.ready(req.Provider) {
			return nil, errors.New("L’account deve essere collegato prima di inviare")
		}
		if req.Method == "edit" {
			return e.edit(ctx, p, req)
		}
		return e.send(ctx, p, req)
	}
}
