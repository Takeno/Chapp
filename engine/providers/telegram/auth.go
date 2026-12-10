package telegram

import (
	"context"
	"errors"
	"strings"

	"chapp/core"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/tg"
)

type authPrompt struct {
	ctx    context.Context
	answer chan string
}

func (p *Provider) Auth(ctx context.Context, value string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if value == "" {
		return errors.New("Inserisci il valore richiesto da Telegram")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.pending == nil || p.pending.ctx.Err() != nil {
		return errors.New("Telegram non è in attesa di un dato di accesso")
	}
	p.pending.answer <- value
	p.pending = nil
	return nil
}

func (p *Provider) prompt(ctx context.Context, emit func(core.Event), challenge, detail string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	request := &authPrompt{ctx: ctx, answer: make(chan string, 1)}
	p.mu.Lock()
	p.pending = request
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		if p.pending == request {
			p.pending = nil
		}
		p.mu.Unlock()
	}()
	status(emit, "auth", detail, challenge)
	select {
	case answer := <-request.answer:
		if err := ctx.Err(); err != nil {
			return "", err
		}
		status(emit, "connecting", "Verifica dell’accesso a Telegram…", "")
		return answer, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (p *Provider) signIn(ctx context.Context, client *auth.Client, emit func(core.Event)) error {
	phoneDetail := "Inserisci il numero di telefono con il prefisso internazionale, per esempio +39."
	for {
		phone, err := p.prompt(ctx, emit, "phone", phoneDetail)
		if err != nil {
			return err
		}
		session := auth.NewSession(client, strings.TrimSpace(phone), auth.SessionOptions{})
		state, err := session.Start(ctx)
		if tg.IsPhoneNumberInvalid(err) {
			phoneDetail = "Numero non valido. Inserisci il numero con il prefisso internazionale."
			continue
		}
		if err != nil {
			return err
		}
		if err := p.finishSignIn(ctx, session, state, emit); tg.IsPhoneCodeExpired(err) {
			phoneDetail = "Il codice è scaduto. Inserisci il numero per ricevere un nuovo codice."
			continue
		} else {
			return err
		}
	}
}

func (p *Provider) finishSignIn(ctx context.Context, session *auth.Session, state auth.State, emit func(core.Event)) error {
	var validation string
	for {
		var challenge, detail string
		var submit func(context.Context, string) (auth.State, error)
		switch state.(type) {
		case auth.Ready:
			return nil
		case auth.WaitCode:
			challenge, detail, submit = "code", "Inserisci il codice inviato da Telegram.", session.Code
		case auth.WaitEmailAddress:
			challenge, detail, submit = "email", "Telegram richiede un indirizzo email per verificare l’accesso.", session.SetEmail
		case auth.WaitEmailCode:
			challenge, detail, submit = "code", "Inserisci il codice di verifica inviato per email.", session.EmailCode
		case auth.WaitPassword:
			challenge, detail = "password", "Inserisci la password della verifica in due passaggi di Telegram."
			submit = func(ctx context.Context, password string) (auth.State, error) {
				return session.Password(ctx, auth.PasswordHashFor([]byte(password)))
			}
		case auth.WaitRegistration:
			return errors.New("Questo numero non ha un account Telegram. Completa la registrazione nell’app Telegram")
		case auth.WaitPayment:
			return errors.New("Telegram richiede un pagamento per inviare il codice. Completa questo passaggio nell’app Telegram")
		default:
			return errors.New("Telegram ha richiesto un metodo di accesso non supportato")
		}
		value, err := p.prompt(ctx, emit, challenge, validation+detail)
		if err != nil {
			return err
		}
		if challenge != "password" {
			value = strings.TrimSpace(value)
		}
		next, err := submit(ctx, value)
		validation = ""
		switch {
		case err == nil:
			state = next
		case tg.IsPhoneCodeInvalid(err), tg.IsCodeInvalid(err):
			validation = "Codice non valido. "
		case tg.IsPasswordHashInvalid(err), errors.Is(err, auth.ErrPasswordInvalid):
			validation = "Password non valida. "
		case tg.IsEmailInvalid(err):
			validation = "Indirizzo email non valido. "
		default:
			return err
		}
	}
}
