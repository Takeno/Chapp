package discord

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"chapp/core"
)

type credentialStore interface {
	Load() (string, error)
	Save(string) error
	Delete() error
}

type Provider struct {
	vault    credentialStore
	api      apiClient
	login    func(context.Context, func(string)) (string, error)
	gateway  func(context.Context, string, func(string, json.RawMessage) error) error
	commands chan string
	stopped  chan struct{}

	mu   sync.RWMutex
	live *session
}

type session struct {
	reactionRefresh reactionRefreshQueue
	ctx             context.Context
	token           string
	dir             *directory
	emit            func(core.Event)
	history         sync.WaitGroup
	requests        chan string
	scheduled       map[string]bool
	invalidate      context.CancelCauseFunc
}

var _ core.Provider = (*Provider)(nil)

func New(dir string) *Provider {
	return &Provider{vault: keychain(dir), api: newAPI(), login: remoteLogin, gateway: gateway, commands: make(chan string), stopped: make(chan struct{})}
}

func (p *Provider) AllowsChat(id string) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.live != nil && p.live.ctx.Err() == nil && p.live.dir.peer(id) != ""
}

func (p *Provider) Auth(ctx context.Context, action string) error {
	if action != "connect" && action != "disconnect" {
		return errors.New("Azione Discord sconosciuta")
	}
	select {
	case <-p.stopped:
		return errors.New("Riavvia Chapp per ricollegare Discord.")
	case <-ctx.Done():
		return ctx.Err()
	case p.commands <- action:
		return nil
	}
}

var errKeychain = errors.New("Portachiavi non disponibile. Controlla i permessi di Chapp e riprova.")

func (p *Provider) Run(ctx context.Context, emit func(core.Event)) error {
	defer close(p.stopped)
	prompt := func(detail string) {
		emit(core.Event{Status: &core.Status{State: "auth", Challenge: "connect", Detail: detail}})
	}
	fail := func(err error) { emit(core.Event{Status: &core.Status{State: "error", Detail: err.Error()}}) }
	var done chan error
	var stop context.CancelFunc
	start := func(token string) {
		var run context.Context
		run, stop = context.WithCancel(ctx)
		done = make(chan error, 1)
		go func(result chan error) { result <- p.runAccount(run, token, emit) }(done)
	}
	halt := func() {
		if done != nil {
			stop()
			<-done
			done = nil
		}
	}
	defer halt()
	token, err := p.vault.Load()
	switch {
	case err != nil:
		fail(errKeychain)
	case token == "":
		prompt("")
	default:
		start(token)
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case action := <-p.commands:
			if action == "disconnect" {
				halt()
				if p.vault.Delete() != nil {
					fail(errKeychain)
				} else {
					prompt("")
				}
			} else if done == nil {
				start("")
			}
		case err := <-done:
			stop()
			done = nil
			if ctx.Err() != nil {
				return nil
			}
			switch {
			case errors.Is(err, errCaptcha):
				prompt("Discord richiede un CAPTCHA. Completa le verifiche nell’app ufficiale prima di riprovare.")
			case errors.Is(err, errUnauthorized):
				if p.vault.Delete() != nil {
					fail(errKeychain)
				} else {
					prompt(errUnauthorized.Error())
				}
			case errors.Is(err, errKeychain), errors.Is(err, errRestricted):
				fail(err)
			default:
				prompt("Accesso non completato. Verifica Discord sul telefono e richiedi un nuovo codice.")
			}
		}
	}
}

func (p *Provider) runAccount(ctx context.Context, token string, emit func(core.Event)) error {
	persist := token == ""
	if persist {
		emit(core.Event{Status: &core.Status{State: "connecting", Detail: "Preparazione del codice QR…"}})
		var err error
		token, err = p.login(ctx, func(qr string) { emit(core.Event{Status: &core.Status{State: "auth", Challenge: "qr", Detail: qr}}) })
		if errors.Is(err, errCaptcha) {
			return errCaptcha
		}
		if err != nil || token == "" {
			return errors.New("Accesso non completato")
		}
	}
	delay := 3 * time.Second
	for ctx.Err() == nil {
		emit(core.Event{Status: &core.Status{State: "connecting"}})
		run, cancel := context.WithCancelCause(ctx)
		s := &session{ctx: run, token: token, emit: emit, invalidate: cancel}
		var setupErr error
		err := p.gateway(run, token, func(name string, data json.RawMessage) error {
			if name == "READY" {
				if s.dir != nil {
					return errRestricted
				}
				var r roster
				if json.Unmarshal(data, &r) != nil || !validID(r.User.ID) || r.User.Bot || r.RequiredAction != "" || r.Relationships == nil || r.Channels == nil {
					return errRestricted
				}
				emit(core.Event{AccountID: r.User.ID})
				// The core cancels this context if the identity does not match this profile.
				if run.Err() != nil {
					return run.Err()
				}
				if r.AuthToken != "" && r.AuthToken != token {
					token = r.AuthToken
					s.token = token
					persist = true
				}
				if persist {
					if p.vault.Save(token) != nil {
						setupErr = errKeychain
						return setupErr
					}
					persist = false
				}
				s.dir = r.directory()
				chats := s.dir.chats()
				p.mu.Lock()
				p.live = s
				p.mu.Unlock()
				for _, chat := range chats {
					emit(core.Event{Chat: &chat})
				}
				p.startHistory(s, chats)
				emit(core.Event{Status: &core.Status{State: "ready", Detail: "Solo messaggi privati individuali con amici Discord."}})
				return nil
			}
			return p.dispatch(s, name, data)
		})
		if errors.Is(context.Cause(run), errUnauthorized) {
			err = errUnauthorized
		}
		cancel(nil)
		p.mu.Lock()
		p.live = nil
		p.mu.Unlock()
		s.history.Wait()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if setupErr != nil {
			return setupErr
		}
		if errors.Is(err, errUnauthorized) || errors.Is(err, errRestricted) {
			return err
		}
		if s.dir != nil {
			delay = 3 * time.Second
		}
		emit(core.Event{Status: &core.Status{State: "offline", Detail: "Connessione Discord interrotta."}})
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		delay = min(2*delay, 2*time.Minute)
	}
	return ctx.Err()
}
