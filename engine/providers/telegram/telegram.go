// Package telegram connects the inbox to a personal Telegram account.
package telegram

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"chapp/core"
	gotd "github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/peers"
	"github.com/gotd/td/telegram/updates"
	"github.com/gotd/td/telegram/user"
	"github.com/gotd/td/tg"
)

const providerName = "telegram"

type Provider struct {
	dir         string
	mu          sync.Mutex
	running     bool
	connection  *connection
	pending     *authPrompt
	cachedChats []string
}

type connection struct {
	client        *user.User
	cache         *peers.InmemoryCache
	storage       *updates.FileStorage
	emit          func(core.Event)
	avatarMu      sync.Mutex
	avatarHints   map[string]avatarHint
	outboxReads   chan outboxRead
	runCtx        context.Context
	mutes         muteState
	muteBind      sync.Once
	muteConnected atomic.Bool
	muteRefresh   chan struct{}
	muteWrites    chan struct{}
	muteLookups   chan struct{}
	muteRetryAt   atomic.Int64
}

var _ core.Provider = (*Provider)(nil)

func New(dir string) *Provider { return &Provider{dir: dir} }

func (p *Provider) Run(ctx context.Context, emit func(core.Event)) error {
	p.mu.Lock()
	if p.running {
		p.mu.Unlock()
		return errors.New("Telegram è già in esecuzione")
	}
	p.running = true
	cached := p.cachedChats
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.connection = nil
		p.running = false
		p.mu.Unlock()
	}()

	conn, err := openConnection(ctx, emit, func(ctx context.Context, creds apiCredentials) (*connection, error) {
		return p.startConnection(ctx, emit, creds)
	})
	if err != nil || conn == nil {
		return err
	}
	defer conn.client.Close()
	if err := ctx.Err(); err != nil {
		return err
	}
	p.mu.Lock()
	p.connection = conn
	p.mu.Unlock()
	readsCtx, stopReads := context.WithCancel(ctx)
	readsDone := make(chan struct{})
	go func() {
		defer close(readsDone)
		conn.runOutboxReads(readsCtx, func(receipt core.OutgoingRead) { conn.publish(core.Event{Read: &receipt}) })
	}()
	defer func() { stopReads(); <-readsDone }()
	conn.publish(core.Event{Status: &core.Status{State: "ready", Detail: "Sincronizzazione delle conversazioni recenti…"}})
	muteCtx, stopMutes := context.WithCancel(ctx)
	mutesDone := make(chan struct{})
	go func() {
		defer close(mutesDone)
		conn.runMuteRefresh(muteCtx, cached)
	}()
	defer func() { stopMutes(); <-mutesDone }()
	syncCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	err = conn.syncRecent(syncCtx)
	cancel()
	if ctx.Err() == nil {
		detail := "Account Telegram collegato."
		if err != nil {
			detail += " Sincronizzazione iniziale incompleta."
		}
		conn.publish(core.Event{Status: &core.Status{State: "ready", Detail: detail}})
	}
	if err := conn.client.Wait(ctx); err != nil {
		return err
	}
	conn.publish(core.Event{Status: &core.Status{State: "offline", Detail: "Telegram disconnesso"}})
	return nil
}

func (p *Provider) startConnection(ctx context.Context, emit func(core.Event), creds apiCredentials) (*connection, error) {
	if err := prepareDirectory(p.dir); err != nil {
		return nil, fmt.Errorf("Protezione della sessione Telegram: %w", err)
	}

	dispatcher := tg.NewUpdateDispatcher()
	conn := &connection{
		cache:       &peers.InmemoryCache{},
		storage:     updates.NewFileStorage(filepath.Join(p.dir, user.UpdatesFile)),
		emit:        emit,
		runCtx:      ctx,
		muteRefresh: make(chan struct{}, 1),
		muteWrites:  make(chan struct{}, 1),
		muteLookups: make(chan struct{}, 1),
	}
	dispatcher.OnNewMessage(func(ctx context.Context, entities tg.Entities, update *tg.UpdateNewMessage) error {
		conn.publishMessage(ctx, entities, update.Message, core.Event{})
		return nil
	})
	dispatcher.OnNewChannelMessage(func(ctx context.Context, entities tg.Entities, update *tg.UpdateNewChannelMessage) error {
		conn.publishMessage(ctx, entities, update.Message, core.Event{})
		return nil
	})
	dispatcher.OnEditMessage(func(ctx context.Context, entities tg.Entities, update *tg.UpdateEditMessage) error {
		conn.publishMessage(ctx, entities, update.Message, core.Event{EditOnly: true})
		return nil
	})
	dispatcher.OnEditChannelMessage(func(ctx context.Context, entities tg.Entities, update *tg.UpdateEditChannelMessage) error {
		conn.publishMessage(ctx, entities, update.Message, core.Event{EditOnly: true})
		return nil
	})
	registerReactions(dispatcher, conn.publish)
	conn.registerTyping(dispatcher)
	conn.registerOutboxReads(dispatcher)
	conn.registerMutes(dispatcher)
	client, err := user.New(creds.id, creds.hash, user.Options{
		Client: gotd.Options{
			SessionStorage:    sessionFile(filepath.Join(p.dir, user.SessionFile)),
			OnConnectionState: conn.onMuteConnect,
		},
		Dir:     p.dir,
		Handler: dispatcher,
		Updates: updates.Config{Storage: conn.storage, AccessHasher: conn.storage},
		Peers:   peers.Options{Cache: conn.cache},
		Auth: user.AuthFunc(func(ctx context.Context, client *gotd.Client) error {
			return p.signIn(ctx, client.Auth(), emit)
		}),
		MaxLoginWait: -1,
	})
	if err != nil {
		return nil, fmt.Errorf("Avvio di Telegram: %w", err)
	}
	conn.client = client
	if err := client.Start(ctx, gotd.WithLifetime(ctx)); err != nil {
		return nil, fmt.Errorf("Accesso a Telegram: %w", err)
	}
	return conn, nil
}

func (c *connection) publish(event core.Event) {
	id := c.client.ID()
	if id == 0 {
		return
	}
	event.Provider = providerName
	event.AccountID = strconv.FormatInt(id, 10)
	c.emit(event)
}

func status(emit func(core.Event), state, detail, challenge string) {
	emit(core.Event{Provider: providerName, Status: &core.Status{
		State: state, Detail: detail, Challenge: challenge,
	}})
}
