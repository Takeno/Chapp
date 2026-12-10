package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"
)

var (
	errUploadSize   = errors.New("Il file supera il limite di caricamento consentito da Discord per questo account.")
	errUnauthorized = errors.New("Sessione Discord scaduta. Collega di nuovo l’account.")
	errRestricted   = errors.New("Accesso rifiutato. Verifica l’account nell’app Discord.")
	errSlowDown     = errors.New("Troppe richieste a Discord. Attendi prima di riprovare.")
	errUnavailable  = errors.New("Discord non disponibile. Controlla la chat prima di ripetere l’operazione.")
	errNoFriend     = errors.New("Puoi scrivere solo in una chat individuale con un amico Discord confermato.")
)

type apiClient struct{ http *http.Client }

func newAPI() apiClient {
	return apiClient{http: &http.Client{
		Timeout:       15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (a apiClient) request(ctx context.Context, token, method, path string, body, out any) error {
	var reader io.Reader
	var size int64
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return errUnavailable
		}
		reader = bytes.NewReader(data)
		size = int64(len(data))
	}
	return a.requestBody(ctx, token, method, path, "application/json", reader, size, out)
}

func (a apiClient) requestBody(ctx context.Context, token, method, path, contentType string, reader io.Reader, size int64, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, "https://discord.com/api/v10"+path, reader)
	if err != nil {
		return errUnavailable
	}
	req.Header.Set("Authorization", token)
	req.Header.Set("User-Agent", "Chapp/1.0 (macOS)")
	if reader != nil {
		req.ContentLength = size
		req.Header.Set("Content-Type", contentType)
	}
	res, err := a.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errUnavailable
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 413:
		return errUploadSize
	case 400:
		var detail struct{ Code int }
		if json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&detail) == nil && detail.Code == 40005 {
			return errUploadSize
		}
		return errUnavailable
	case 401:
		return errUnauthorized
	case 403:
		return errRestricted
	case 429:
		return errSlowDown
	case 200, 201, 204:
	default:
		return errUnavailable
	}
	if out != nil {
		if err := json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(out); err != nil {
			return errUnavailable
		}
	}
	return nil
}

// Recheck on each explicit write, so an obsolete Gateway snapshot cannot by
// itself authorize a message. A failed lookup never falls back to cached data.
func (a apiClient) friend(ctx context.Context, token, id string) (bool, error) {
	var list []relation
	if err := a.request(ctx, token, "GET", "/users/@me/relationships", nil, &list); err != nil {
		return false, err
	}
	if list == nil {
		return false, errUnavailable
	}
	for _, r := range list {
		if r.id() == id {
			return r.confirmed(), nil
		}
	}
	return false, nil
}
