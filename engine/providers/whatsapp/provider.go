// Package whatsapp connects the local inbox to a WhatsApp linked-device session.
package whatsapp

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"chapp/core"
	_ "github.com/mattn/go-sqlite3"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

const providerName = "whatsapp"

var (
	errReconnect = errors.New("reconnect WhatsApp")
	errRetry     = errors.New("retry WhatsApp after a delay")
)

type Provider struct {
	dir string
	mu  sync.Mutex

	running     bool
	active      *session
	online      atomic.Bool
	cachedChats []string
}

var _ core.Provider = (*Provider)(nil)

type session struct {
	ctx         context.Context
	client      *whatsmeow.Client
	refresh     chan struct{}
	presence    chan struct{}
	pairing     atomic.Bool
	ready       atomic.Bool
	muteTargets sync.Map // Map from normalized chat JIDs to app-state JIDs.
	muteWrites  chan struct{}
	recovering  sync.Mutex
	recovery    atomic.Pointer[stickerRequest]
}

func New(dir string) *Provider { return &Provider{dir: dir} }

func openStore(ctx context.Context, dir string) (*sqlstore.Container, error) {
	path, err := filepath.Abs(filepath.Join(dir, "session.sqlite3"))
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	if err := file.Chmod(0600); err != nil {
		file.Close()
		return nil, err
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	address := url.URL{Scheme: "file", Path: path, RawQuery: "_foreign_keys=on&_busy_timeout=5000"}
	return sqlstore.New(ctx, "sqlite3", address.String(), nil)
}

func (p *Provider) Run(ctx context.Context, emit func(core.Event)) error {
	p.mu.Lock()
	if p.running {
		p.mu.Unlock()
		return errors.New("WhatsApp è già in esecuzione")
	}
	p.running = true
	cachedChats := p.cachedChats
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.running = false
		p.mu.Unlock()
	}()

	if ctx.Err() != nil {
		return nil
	}
	db, err := openStore(ctx, p.dir)
	if err != nil {
		return fmt.Errorf("apertura sessione WhatsApp: %w", err)
	}
	defer db.Close()

	status := func(state, detail, challenge string) {
		emit(core.Event{Provider: providerName, Status: &core.Status{State: state, Detail: detail, Challenge: challenge}})
	}
	delay := time.Second
	for ctx.Err() == nil {
		status("connecting", "Connessione a WhatsApp…", "")
		err := p.runSession(ctx, db, cachedChats, emit, status)
		switch {
		case ctx.Err() != nil:
			return nil
		case errors.Is(err, errReconnect):
			delay = time.Second
		case errors.Is(err, errRetry):
			timer := time.NewTimer(delay)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return nil
			}
			delay = min(delay*2, 30*time.Second)
		default:
			return err
		}
	}
	return nil
}

func (p *Provider) runSession(parent context.Context, db *sqlstore.Container, cachedChats []string, emit func(core.Event), status func(string, string, string)) error {
	device, err := db.GetFirstDevice(parent)
	if err != nil {
		return fmt.Errorf("lettura sessione WhatsApp: %w", err)
	}
	deviceID := device.GetJID()
	ctx, cancel := context.WithCancel(parent)
	client := whatsmeow.NewClient(device, nil)
	client.SetMediaHTTPClient(sdkMediaHTTPClient)
	client.BackgroundEventCtx = ctx
	client.EmitAppStateEventsOnFullSync = true
	client.DisableLoginAutoReconnect = true // Reopen the session just saved by QR pairing.
	active := &session{
		ctx: ctx, client: client,
		refresh: make(chan struct{}, 1), presence: make(chan struct{}, 1), muteWrites: make(chan struct{}, 1),
	}
	active.pairing.Store(deviceID.IsEmpty())
	incoming := make(chan any, 64)
	enqueue := func(event any) {
		select {
		case incoming <- event:
		case <-ctx.Done():
		}
	}
	client.AddEventHandler(func(event any) {
		switch event.(type) {
		case *events.Connected, *events.Disconnected, events.PermanentDisconnect,
			*events.Message, *events.Receipt, *events.HistorySync, *events.PairSuccess,
			*events.ManualLoginReconnect, *events.JoinedGroup, *events.GroupInfo,
			*events.ChatPresence, *events.PushNameSetting, *events.AppStateSyncComplete, *events.Mute:
			enqueue(event)
		}
	})
	p.mu.Lock()
	p.active = active
	p.mu.Unlock()
	defer func() {
		cancel()
		p.mu.Lock()
		p.active = nil
		p.mu.Unlock()
		client.Disconnect()
		client.RemoveEventHandlers()
	}()

	var qr <-chan whatsmeow.QRChannelItem
	if active.pairing.Load() {
		// Register the QR channel before connecting so it sees the first pairing code.
		// https://pkg.go.dev/go.mau.fi/whatsmeow#Client.GetQRChannel
		qr, err = client.GetQRChannel(ctx)
		if err != nil {
			return fmt.Errorf("inizializzazione QR WhatsApp: %w", err)
		}
	}
	accountAnnounced := false
	announceAccount := func() bool {
		if deviceID.IsEmpty() || ctx.Err() != nil {
			return false
		}
		if !accountAnnounced {
			emit(core.Event{Provider: providerName, AccountID: deviceID.ToNonAD().String()})
			accountAnnounced = true
		}
		return ctx.Err() == nil
	}
	messages := newInbox(ctx, client, db.LIDMap, func(event core.Event) {
		if announceAccount() {
			emit(event)
		}
	})
	messages.session = active
	if announceAccount() {
		messages.loadMutes(cachedChats)
	}
	if err := client.ConnectContext(ctx); err != nil {
		status("offline", "Connessione a WhatsApp interrotta. Nuovo tentativo in corso.", "")
		return errRetry
	}
	loadedGroups := false
	var lastPresence types.Presence
	publishPresence := func() {
		if !active.ready.Load() || !client.IsConnected() || !client.IsLoggedIn() {
			return
		}
		state := types.PresenceUnavailable
		if p.online.Load() {
			state = types.PresenceAvailable
		}
		if state != lastPresence {
			// The server sends chat typing updates only while we are available.
			// https://pkg.go.dev/go.mau.fi/whatsmeow/types/events#ChatPresence
			presenceCtx, cancelPresence := context.WithTimeout(ctx, 5*time.Second)
			defer cancelPresence()
			if err := client.SendPresence(presenceCtx, state); err == nil {
				lastPresence = state
			}
		}
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-active.presence:
			publishPresence()
		case <-active.refresh:
			if active.pairing.Load() && qr != nil {
				return errReconnect
			}
		case item, ok := <-qr:
			if !ok {
				qr = nil
				continue
			}
			switch item.Event {
			case whatsmeow.QRChannelEventCode:
				if active.pairing.Load() {
					status("auth", item.Code, "qr")
				}
			case whatsmeow.QRChannelTimeout.Event:
				if active.pairing.Load() {
					status("offline", "Il codice QR WhatsApp è scaduto. Ne verrà generato uno nuovo.", "")
					return errRetry
				}
			case whatsmeow.QRChannelEventError:
				status("offline", "Collegamento WhatsApp interrotto. Verrà generato un nuovo codice QR.", "")
				return errRetry
			case whatsmeow.QRChannelEventPasskeyRequest, whatsmeow.QRChannelEventPasskeyResponse:
				return errors.New("WhatsApp richiede una passkey per collegare questo dispositivo")
			}
		case event := <-incoming:
			switch evt := event.(type) {
			case *events.PairSuccess:
				deviceID = evt.ID
				active.pairing.Store(false)
				status("connecting", "Collegamento WhatsApp completato. Accesso in corso…", "")
			case *events.ManualLoginReconnect:
				return errReconnect
			case *events.Connected:
				if !client.IsConnected() || !client.IsLoggedIn() {
					continue
				}
				if deviceID.IsEmpty() {
					return errors.New("identità dell’account WhatsApp assente")
				}
				if !announceAccount() {
					return ctx.Err()
				}
				active.pairing.Store(false)
				active.ready.Store(true)
				status("ready", "WhatsApp connesso", "")
				lastPresence = ""
				publishPresence()
				if !loadedGroups {
					loadedGroups = true
					go func() {
						groups, err := client.GetJoinedGroups(ctx)
						if err == nil {
							enqueue(groups)
						}
					}()
				}
			case *events.Disconnected:
				if !client.IsConnected() || !client.IsLoggedIn() {
					active.ready.Store(false)
					status("offline", "Connessione a WhatsApp interrotta. Nuovo tentativo in corso.", "")
				}
			case *events.LoggedOut:
				active.ready.Store(false)
				if !deviceID.IsEmpty() {
					// SDK logout cleanup runs asynchronously. Ensure the stored ID is gone before pairing again.
					if err := db.DeleteDevice(parent, &store.Device{ID: &deviceID}); err != nil {
						return fmt.Errorf("rimozione sessione WhatsApp revocata: %w", err)
					}
				}
				return errReconnect
			case events.PermanentDisconnect:
				return fmt.Errorf("WhatsApp ha interrotto la connessione (%s)", evt.PermanentDisconnectDescription())
			case *events.Message:
				if !active.handleRecovery(evt, messages) {
					messages.receive(evt, false, "", types.EmptyJID)
				}
			case *events.Receipt:
				messages.receipt(evt)
			case *events.ChatPresence:
				if p.online.Load() {
					messages.typing(evt)
				}
			case *events.PushNameSetting:
				lastPresence = ""
				publishPresence()
			case *events.AppStateSyncComplete:
				if evt.Name == appstate.WAPatchCriticalBlock && lastPresence == "" {
					publishPresence()
				}
			case *events.Mute:
				messages.applyMute(evt)
			case *events.HistorySync:
				messages.history(evt.Data, time.Now())
			case []*types.GroupInfo:
				for _, group := range evt {
					messages.groupName(group.JID, group.Name)
				}
			case *events.JoinedGroup:
				messages.groupName(evt.JID, evt.Name)
			case *events.GroupInfo:
				if evt.Name != nil {
					messages.groupName(evt.JID, evt.Name.Name)
				}
			}
		}
	}
}

func (p *Provider) currentSession() *session {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.active
}

func (p *Provider) Auth(ctx context.Context, value string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if value != "" && value != "retry" {
		return errors.New("scansiona il codice QR con WhatsApp sul telefono")
	}
	active := p.currentSession()
	if active == nil || !active.pairing.Load() || active.ctx.Err() != nil {
		return errors.New("nessun collegamento WhatsApp tramite QR in corso")
	}
	select {
	case active.refresh <- struct{}{}:
	default:
	}
	return nil
}

func (p *Provider) Send(ctx context.Context, chatID, text string, replyTo *core.Message) (core.Message, error) {
	jid, err := parseChatID(chatID)
	if err != nil {
		return core.Message{}, err
	}
	if strings.TrimSpace(text) == "" {
		return core.Message{}, errors.New("il messaggio WhatsApp è vuoto")
	}
	if err := validateReplyTarget(chatID, replyTo); err != nil {
		return core.Message{}, err
	}
	active, err := p.connectedSession(ctx)
	if err != nil {
		return core.Message{}, err
	}
	sendCtx, cancel := active.requestContext(ctx)
	defer cancel()
	quote, err := active.quoteForReply(sendCtx, replyTo)
	if err != nil {
		return core.Message{}, err
	}
	response, err := active.client.SendMessage(sendCtx, jid, textWithContext(text, quote))
	if err != nil {
		return core.Message{}, fmt.Errorf("invio WhatsApp: %w", err)
	}
	return confirmedMessage(response, chatID, text)
}

func confirmedMessage(response whatsmeow.SendResponse, chatID, text string) (core.Message, error) {
	if response.Timestamp.IsZero() || response.ID == "" {
		return core.Message{}, errors.New("WhatsApp non ha confermato l’invio")
	}
	return core.Message{
		ID: response.ID, ChatID: chatID, NativeChatID: nativeID(response.Chat),
		Sender: "Tu", SenderID: nativeID(response.Sender), Text: text,
		Time: response.Timestamp.Unix(), Outgoing: true,
	}, nil
}

func parseChatID(chatID string) (types.JID, error) {
	jid, err := types.ParseJID(chatID)
	if err != nil || jid != jid.ToNonAD() || jid.String() != chatID || !supportedChat(jid) {
		return types.EmptyJID, errors.New("conversazione WhatsApp non valida")
	}
	return jid, nil
}

func (p *Provider) connectedSession(ctx context.Context) (*session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	active := p.currentSession()
	if active == nil || active.ctx.Err() != nil || !active.ready.Load() || !active.client.IsConnected() || !active.client.IsLoggedIn() {
		return nil, errors.New("WhatsApp non è connesso")
	}
	return active, nil
}

func (s *session) requestContext(ctx context.Context) (context.Context, context.CancelFunc) {
	request, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.ctx, cancel)
	return request, func() {
		stop()
		cancel()
	}
}
