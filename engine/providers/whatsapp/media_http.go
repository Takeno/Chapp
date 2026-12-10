package whatsapp

import (
	"errors"
	"io"
	"net/http"
	"time"
)

var (
	errMediaTooLarge   = errors.New("allegato WhatsApp oltre il limite di 32 MiB")
	sdkMediaHTTPClient = newMediaHTTPClient()
)

type mediaLimitKey struct{}

type mediaTransport struct{ base http.RoundTripper }

func newMediaHTTPClient() *http.Client {
	client := newAvatarHTTPClient()
	client.Timeout = 60 * time.Second
	client.Transport = mediaTransport{base: client.Transport}
	return client
}

func (t mediaTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if !validWhatsAppCDNURL(req.URL) {
		return nil, errors.New("destinazione media WhatsApp non valida")
	}
	response, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	limit, capDownload := req.Context().Value(mediaLimitKey{}).(int64)
	if req.Method == http.MethodGet && response.StatusCode == http.StatusOK && capDownload {
		if response.ContentLength > limit {
			limit = -1
		}
		response.Body = &mediaResponseBody{ReadCloser: response.Body, remaining: limit}
	}
	return response, nil
}

type mediaResponseBody struct {
	io.ReadCloser
	remaining int64
}

func (b *mediaResponseBody) Read(buf []byte) (int, error) {
	if b.remaining < 0 {
		return 0, errMediaTooLarge
	}
	// Consume at most one byte past the limit to distinguish EOF from a larger response.
	if int64(len(buf)) > b.remaining+1 {
		buf = buf[:b.remaining+1]
	}
	n, err := b.ReadCloser.Read(buf)
	if int64(n) > b.remaining {
		b.remaining = -1
		return 0, errMediaTooLarge
	}
	b.remaining -= int64(n)
	return n, err
}
