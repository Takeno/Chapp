// Package demo exercises the same provider contract using two offline accounts.
package demo

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"chapp/core"
)

var _ core.Provider = (*Provider)(nil)
var _ core.MediaProvider = (*Provider)(nil)

type Provider struct {
	outbox chan core.Message
}

func New() *Provider { return &Provider{outbox: make(chan core.Message, 16)} }

func (p *Provider) Run(ctx context.Context, emit func(core.Event)) error {
	emit(core.Event{Status: &core.Status{State: "ready", Detail: "Account dimostrativo locale"}})
	for {
		select {
		case <-ctx.Done():
			return nil
		case sent := <-p.outbox:
			chat := sent.ChatID
			emit(core.Event{Typing: &core.Typing{ChatID: chat, SenderID: "demo", Sender: "Demo", Active: true}})
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(1400 * time.Millisecond):
			}
			now := time.Now().Unix()
			emit(core.Event{
				Read:    &core.OutgoingRead{ChatID: chat, MessageIDs: []string{sent.ID}, ReadAt: now},
				Message: &core.Message{ID: rand.Text(), ChatID: chat, SenderID: "demo", Sender: "Demo", Text: "Ricevuto! Questa è una risposta automatica della demo.", Time: now},
			})
		}
	}
}

func (p *Provider) Send(ctx context.Context, chatID, text string, _ *core.Message) (core.Message, error) {
	sent := core.Message{ID: rand.Text(), ChatID: chatID, Sender: "Tu", Text: text, Time: time.Now().Unix(), Outgoing: true}
	select {
	case <-ctx.Done():
		return core.Message{}, ctx.Err()
	case p.outbox <- sent:
		return sent, nil
	}
}

func (p *Provider) SendMedia(ctx context.Context, chatID, caption string, media core.Media, _ []byte, reply *core.Message) (core.Message, error) {
	sent, err := p.Send(ctx, chatID, caption, reply)
	sent.Media = &media
	return sent, err
}

// Outgoing files already live in the local cache. The demo has no remote storage.
func (*Provider) DownloadMedia(context.Context, core.Message) ([]byte, error) {
	return nil, errors.New("Allegato demo non presente nella cache")
}

// The demo is its own endpoint. It accepts activity locally so the same
// dispatch, queue and acknowledgment paths run without a network session.
func (*Provider) SetTyping(ctx context.Context, _ string, _ bool) error {
	return ctx.Err()
}

func (*Provider) SetMute(ctx context.Context, _ string, _ int64) error {
	return ctx.Err()
}

func (*Provider) MarkRead(ctx context.Context, _ string, _ []core.Message) error {
	return ctx.Err()
}

func (*Provider) Edit(ctx context.Context, _ core.Message, _ string) error {
	return ctx.Err()
}

func (*Provider) SetReaction(ctx context.Context, _ core.Message, _ string) (*core.ReactionUpdate, error) {
	return nil, ctx.Err()
}

func (*Provider) Auth(context.Context, string) error {
	return errors.New("Il profilo demo è già attivo")
}

type line struct {
	sender, body string
	minutes      int
}
type thread struct {
	network, id, title string
	unread             int
	lines              []line
}

func Seed(store *core.Store, now time.Time) error {
	threads := []thread{
		{"whatsapp", "giulia", "Giulia Rossi", 0, []line{
			{"Giulia", "Hai visto le previsioni per sabato? Finalmente sole sul lago.", 58},
			{"Tu", "Sì! Potremmo prendere il battello da Como e scendere a Bellagio.", 52},
			{"Giulia", "Mi piace. Porto la macchina fotografica, la luce del mattino lì è bellissima.", 49},
			{"Tu", "Allora ci troviamo davanti alla stazione alle nove?", 27},
			{"Giulia", "Perfetto, ci vediamo sabato! ☀️", 3},
		}},
		{"telegram", "studio", "Studio Forma", 2, []line{{"Nina", "Ho caricato le tre proposte per il manifesto.", 70}, {"Leo", "La seconda funziona bene anche in piccolo.", 24}, {"Nina", "Ne parliamo domani in studio?", 18}}},
		{"whatsapp", "lorenzo", "Lorenzo Bianchi", 0, []line{{"Tu", "Com’è andata la prima prova?", 92}, {"Lorenzo", "Abbiamo finalmente trovato il ritmo giusto 🎶", 46}}},
		{"telegram", "letture", "Circolo di lettura", 1, []line{{"Ada", "Questa volta ci troviamo in biblioteca.", 130}, {"Marta", "Ci sono anch’io giovedì!", 86}}},
		{"whatsapp", "casa", "Casa", 0, []line{{"Anna", "Stasera preparo la pasta fresca.", 180}, {"Tu", "Al dolce ci penso io.", 138}}},
		{"telegram", "andrea", "Andrea Moretti", 0, []line{{"Andrea", "Ti mando gli appunti della passeggiata.", 1440}, {"Tu", "Grazie per il percorso!", 1320}}},
		{"whatsapp", "sara", "Sara Conti", 0, []line{{"Sara", "Ho prenotato il tavolo vicino alla finestra.", 1550}}},
		{"telegram", "sentieri", "Sentieri aperti", 0, []line{{"Luca", "Il ritrovo è al parcheggio del rifugio.", 2890}}},
	}
	var events []core.Event
	for _, c := range threads {
		events = append(events, core.Event{Provider: c.network, Chat: &core.Chat{ID: c.id, Title: c.title}})
		for i, l := range c.lines {
			events = append(events, core.Event{Provider: c.network, History: i < len(c.lines)-c.unread, Message: &core.Message{
				ID: fmt.Sprintf("demo-%d", i), ChatID: c.id, Sender: l.sender, Text: l.body,
				Time: now.Add(-time.Duration(l.minutes) * time.Minute).Unix(), Outgoing: l.sender == "Tu",
			}})
		}
	}
	return store.SeedOnce(events)
}
