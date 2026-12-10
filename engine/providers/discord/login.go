package discord

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const (
	discordLoginOrigin   = "https://discord.com"
	discordQRGateway     = "wss://remote-auth-gateway.discord.gg/?v=2"
	discordQRExchange    = discordLoginOrigin + "/api/v9/users/@me/remote-auth/login"
	discordQRLimit       = 5 * time.Minute
	discordQRMessageSize = 8 * 1024
)

var errCaptcha = errors.New("Discord requires a CAPTCHA to sign in")

type remoteAuthPacket struct {
	Op                   string `json:"op"`
	HeartbeatIntervalMS  int64  `json:"heartbeat_interval"`
	TimeoutMS            int64  `json:"timeout_ms"`
	EncryptedNonce       string `json:"encrypted_nonce"`
	Fingerprint          string `json:"fingerprint"`
	EncryptedUserPayload string `json:"encrypted_user_payload"`
	Ticket               string `json:"ticket"`
}

// remoteLogin starts one locally initiated Discord QR session. showQR runs
// synchronously and should only publish the verified URL before returning.
func remoteLogin(ctx context.Context, showQR func(string)) (string, error) {
	return remoteLoginAt(ctx, discordQRGateway, discordQRExchange, nil, showQR)
}

func remoteLoginAt(ctx context.Context, gateway, exchange string, transport http.RoundTripper, showQR func(string)) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, discordQRLimit)
	defer cancel()
	if showQR == nil {
		return "", errors.New("Discord QR login requires a QR display")
	}
	if ctx.Err() != nil {
		return "", remoteAuthContextError(ctx)
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return "", errors.New("could not generate Discord QR login key")
	}
	spki, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return "", errors.New("could not encode Discord QR login key")
	}
	digest := sha256.Sum256(spki)
	fingerprint := base64.RawURLEncoding.EncodeToString(digest[:])

	client := &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	conn, _, err := websocket.Dial(ctx, gateway, &websocket.DialOptions{
		HTTPClient: client,
		HTTPHeader: http.Header{"Origin": []string{discordLoginOrigin}},
	})
	if err != nil {
		if ctx.Err() != nil {
			return "", remoteAuthContextError(ctx)
		}
		return "", errors.New("could not connect to Discord QR login")
	}
	defer conn.CloseNow()
	conn.SetReadLimit(discordQRMessageSize)

	var hello remoteAuthPacket
	if err := wsjson.Read(ctx, conn, &hello); err != nil {
		return "", remoteAuthReadError(ctx, err)
	}
	if hello.Op != "hello" || hello.TimeoutMS <= 0 || hello.HeartbeatIntervalMS <= 0 {
		return "", errors.New("invalid Discord QR login greeting")
	}
	limitMS := discordQRLimit.Milliseconds()
	session, stop := context.WithTimeout(ctx, time.Duration(min(hello.TimeoutMS, limitMS))*time.Millisecond)
	defer stop()
	heartbeat := time.NewTicker(time.Duration(min(hello.HeartbeatIntervalMS, limitMS)) * time.Millisecond)
	defer heartbeat.Stop()

	if err := remoteAuthWrite(session, conn, map[string]string{
		"op":                 "init",
		"encoded_public_key": base64.StdEncoding.EncodeToString(spki),
	}); err != nil {
		return "", err
	}
	type readResult struct {
		packet remoteAuthPacket
		err    error
	}
	reads := make(chan readResult, 1)
	go func() {
		for {
			var packet remoteAuthPacket
			err := wsjson.Read(session, conn, &packet)
			select {
			case reads <- readResult{packet, err}:
			case <-session.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()

	next := "nonce_proof"
	waitingForAck := false
	for {
		select {
		case <-session.Done():
			return "", remoteAuthContextError(session)
		case <-heartbeat.C:
			if waitingForAck {
				return "", errors.New("Discord QR login heartbeat was not acknowledged")
			}
			if err := remoteAuthWrite(session, conn, map[string]string{"op": "heartbeat"}); err != nil {
				return "", err
			}
			waitingForAck = true
		case result := <-reads:
			if result.err != nil {
				return "", remoteAuthReadError(session, result.err)
			}
			packet := result.packet
			switch packet.Op {
			case "heartbeat_ack":
				waitingForAck = false
				continue
			case "cancel":
				return "", errors.New("Discord QR login was canceled on the phone")
			}
			if packet.Op != next {
				return "", errors.New("unexpected Discord QR login message")
			}
			switch packet.Op {
			case "nonce_proof":
				nonce, err := remoteAuthDecrypt(key, packet.EncryptedNonce)
				if err != nil || len(nonce) == 0 {
					return "", errors.New("invalid Discord QR login nonce")
				}
				encoded := base64.RawURLEncoding.EncodeToString(nonce)
				clear(nonce)
				if err := remoteAuthWrite(session, conn, map[string]string{"op": "nonce_proof", "nonce": encoded}); err != nil {
					return "", err
				}
				next = "pending_remote_init"
			case "pending_remote_init":
				if packet.Fingerprint != fingerprint {
					return "", errors.New("Discord QR login fingerprint did not match")
				}
				if session.Err() != nil {
					return "", remoteAuthContextError(session)
				}
				showQR(discordLoginOrigin + "/ra/" + fingerprint)
				next = "pending_ticket"
			case "pending_ticket":
				// Validate the encrypted notification without exposing its account details.
				identity, err := remoteAuthDecrypt(key, packet.EncryptedUserPayload)
				if err != nil || len(identity) == 0 {
					return "", errors.New("invalid Discord QR login confirmation")
				}
				clear(identity)
				next = "pending_login"
			case "pending_login":
				return remoteAuthExchange(session, client, exchange, key, fingerprint, packet.Ticket)
			}
		}
	}
}

func remoteAuthContextError(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("Discord QR login expired: %w", context.DeadlineExceeded)
	}
	return fmt.Errorf("Discord QR login canceled: %w", context.Canceled)
}

func remoteAuthWrite(ctx context.Context, conn *websocket.Conn, packet map[string]string) error {
	if err := wsjson.Write(ctx, conn, packet); err != nil {
		if ctx.Err() != nil {
			return remoteAuthContextError(ctx)
		}
		return errors.New("could not send Discord QR login message")
	}
	return nil
}

func remoteAuthReadError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return remoteAuthContextError(ctx)
	}
	if websocket.CloseStatus(err) == 4003 {
		return fmt.Errorf("Discord QR login expired: %w", context.DeadlineExceeded)
	}
	return errors.New("Discord QR login connection ended unexpectedly")
}

func remoteAuthDecrypt(key *rsa.PrivateKey, encoded string) ([]byte, error) {
	ciphertext, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, err
	}
	return rsa.DecryptOAEP(sha256.New(), nil, key, ciphertext, nil)
}

func remoteAuthExchange(ctx context.Context, client *http.Client, endpoint string, key *rsa.PrivateKey, fingerprint, ticket string) (string, error) {
	if ctx.Err() != nil {
		return "", remoteAuthContextError(ctx)
	}
	if ticket == "" {
		return "", errors.New("Discord QR login ticket is missing")
	}
	body, err := json.Marshal(map[string]string{"ticket": ticket})
	if err != nil {
		return "", errors.New("could not encode Discord QR login ticket")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", errors.New("could not prepare Discord QR login request")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Origin", discordLoginOrigin)
	req.Header.Set("Referer", discordLoginOrigin+"/login")
	req.Header.Set("X-Fingerprint", fingerprint)
	response, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", remoteAuthContextError(ctx)
		}
		return "", errors.New("could not exchange Discord QR login ticket")
	}
	defer response.Body.Close()
	var result struct {
		EncryptedToken string          `json:"encrypted_token"`
		CaptchaKey     json.RawMessage `json:"captcha_key"`
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, discordQRMessageSize+1))
	if ctx.Err() != nil {
		return "", remoteAuthContextError(ctx)
	}
	if err != nil || len(raw) > discordQRMessageSize {
		return "", errors.New("could not read Discord QR login response")
	}
	decodeErr := json.Unmarshal(raw, &result)
	if decodeErr == nil && len(result.CaptchaKey) > 0 && string(result.CaptchaKey) != "null" {
		return "", errCaptcha
	}
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("Discord rejected the QR login ticket (HTTP %d)", response.StatusCode)
	}
	if decodeErr != nil {
		return "", errors.New("invalid Discord QR login response")
	}
	token, err := remoteAuthDecrypt(key, result.EncryptedToken)
	defer clear(token)
	if err != nil || len(token) == 0 {
		return "", errors.New("invalid Discord QR login token")
	}
	for _, char := range token {
		if char < '!' || char > '~' {
			return "", errors.New("invalid Discord QR login token")
		}
	}
	if ctx.Err() != nil {
		return "", remoteAuthContextError(ctx)
	}
	return string(token), nil
}
