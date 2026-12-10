package discord

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestRemoteLogin(t *testing.T) {
	const ticket = "synthetic-ticket"
	const expectedToken = "synthetic-token"
	tests := []struct {
		name    string
		mode    string
		wantQR  bool
		wantErr string
	}{
		{name: "full handshake", wantQR: true},
		{name: "fingerprint mismatch", mode: "fingerprint", wantErr: "fingerprint"},
		{name: "mobile cancel", mode: "cancel", wantQR: true, wantErr: "canceled"},
		{name: "context cancel", mode: "context", wantQR: true, wantErr: "canceled"},
		{name: "missing heartbeat acknowledgement", mode: "heartbeat", wantQR: true, wantErr: "heartbeat"},
		{name: "server session timeout", mode: "timeout", wantErr: "expired"},
		{name: "CAPTCHA challenge", mode: "captcha", wantQR: true, wantErr: "CAPTCHA"},
		{name: "redirect not followed", mode: "redirect", wantQR: true, wantErr: "rejected"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			type loginReply struct{ fingerprint, ciphertext string }
			reply := make(chan loginReply, 1)
			qr := make(chan string, 1)
			mux := http.NewServeMux()
			mux.HandleFunc("/gateway", func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Origin") != "https://discord.com" {
					t.Error("missing Discord origin")
				}
				conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: []string{"discord.com"}})
				if err != nil {
					t.Error(err)
					return
				}
				defer conn.CloseNow()
				timeoutMS := 3000
				heartbeatMS := 100
				if tt.mode == "timeout" {
					timeoutMS = 30
					heartbeatMS = 300
				}
				write := func(op string, fields map[string]any) bool {
					if fields == nil {
						fields = make(map[string]any)
					}
					fields["op"] = op
					if err := wsjson.Write(ctx, conn, fields); err != nil {
						t.Errorf("write %s: %v", op, err)
						return false
					}
					return true
				}
				read := func(want string) map[string]string {
					for {
						var packet map[string]string
						if err := wsjson.Read(ctx, conn, &packet); err != nil {
							t.Errorf("read %s: %v", want, err)
							return nil
						}
						if packet["op"] == want {
							return packet
						}
						if packet["op"] != "heartbeat" {
							t.Errorf("want opcode %s, got %s", want, packet["op"])
							return nil
						}
						if !write("heartbeat_ack", nil) {
							return nil
						}
					}
				}
				if !write("hello", map[string]any{"heartbeat_interval": heartbeatMS, "timeout_ms": timeoutMS}) {
					return
				}
				init := read("init")
				if init == nil {
					return
				}
				if tt.mode == "timeout" {
					_, _, _ = conn.Read(ctx)
					return
				}
				spki, err := base64.StdEncoding.DecodeString(init["encoded_public_key"])
				if err != nil {
					t.Error(err)
					return
				}
				parsed, err := x509.ParsePKIXPublicKey(spki)
				publicKey, ok := parsed.(*rsa.PublicKey)
				if err != nil || !ok || publicKey.N.BitLen() != 2048 {
					t.Error("missing 2048-bit RSA public key")
					return
				}
				encrypt := func(value string) string {
					ciphertext, err := rsa.EncryptOAEP(sha256.New(), rand.Reader, publicKey, []byte(value), nil)
					if err != nil {
						t.Error(err)
					}
					return base64.StdEncoding.EncodeToString(ciphertext)
				}
				const nonce = "offline nonces can contain spaces"
				if !write("nonce_proof", map[string]any{"encrypted_nonce": encrypt(nonce)}) {
					return
				}
				if proof := read("nonce_proof"); proof["nonce"] != base64.RawURLEncoding.EncodeToString([]byte(nonce)) {
					t.Error("incorrect nonce response")
					return
				}
				digest := sha256.Sum256(spki)
				fingerprint := base64.RawURLEncoding.EncodeToString(digest[:])
				if tt.mode == "fingerprint" {
					write("pending_remote_init", map[string]any{"fingerprint": "mismatched"})
					return
				}
				qr <- "https://discord.com/ra/" + fingerprint
				if !write("pending_remote_init", map[string]any{"fingerprint": fingerprint}) {
					return
				}
				switch tt.mode {
				case "cancel":
					write("cancel", nil)
					return
				case "context":
					_, _, _ = conn.Read(ctx)
					return
				}
				if read("heartbeat") == nil {
					return
				}
				if tt.mode == "heartbeat" {
					_, _, _ = conn.Read(ctx)
					return
				}
				if !write("heartbeat_ack", nil) || !write("pending_ticket", map[string]any{"encrypted_user_payload": encrypt("123:0:0:offline")}) {
					return
				}
				reply <- loginReply{fingerprint, encrypt(expectedToken)}
				write("pending_login", map[string]any{"ticket": ticket})
			})
			mux.HandleFunc("/exchange", func(w http.ResponseWriter, r *http.Request) {
				var response loginReply
				select {
				case response = <-reply:
				case <-ctx.Done():
					t.Error("unexpected or repeated exchange")
					return
				}
				var body map[string]string
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["ticket"] != ticket || r.Method != http.MethodPost || r.Header.Get("X-Fingerprint") != response.fingerprint {
					t.Error("invalid ticket exchange request")
				}
				switch tt.mode {
				case "captcha":
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"captcha_key":["captcha-required"],"message":"synthetic-ticket"}`))
				case "redirect":
					w.Header().Set("Location", "/unexpected")
					w.WriteHeader(http.StatusTemporaryRedirect)
				default:
					_ = json.NewEncoder(w).Encode(map[string]string{"encrypted_token": response.ciphertext})
				}
			})
			mux.HandleFunc("/unexpected", func(http.ResponseWriter, *http.Request) {
				t.Error("ticket exchange followed an HTTP redirect")
			})
			listener := newLoginTestListener(ctx)
			server := &http.Server{Handler: mux}
			done := make(chan struct{})
			go func() {
				defer close(done)
				_ = server.Serve(listener)
			}()
			defer func() {
				_ = listener.Close()
				_ = server.Close()
				<-done
			}()
			transport := &http.Transport{DialContext: listener.dial}
			defer transport.CloseIdleConnections()
			var receivedQR string
			token, err := remoteLoginAt(ctx, "ws://offline.test/gateway", "http://offline.test/exchange", transport, func(url string) {
				if receivedQR != "" {
					t.Error("QR reported more than once")
				}
				receivedQR = url
				if tt.mode == "context" {
					cancel()
				}
			})
			if tt.wantQR {
				select {
				case expectedQR := <-qr:
					if receivedQR != expectedQR {
						t.Error("missing or incorrect QR URL")
					}
				default:
					t.Error("handshake did not reach QR")
				}
			} else if receivedQR != "" {
				t.Error("unexpected QR URL")
			}
			if tt.wantErr == "" {
				if err != nil || token != expectedToken {
					t.Fatalf("login did not return expected token: %v", err)
				}
			} else if token != "" || err == nil || !strings.Contains(err.Error(), tt.wantErr) || strings.Contains(err.Error(), ticket) {
				t.Fatalf("login did not return expected sanitized error: %v", err)
			}
			if tt.mode == "context" && !errors.Is(err, context.Canceled) {
				t.Error("context cancellation is missing from error")
			}
			if tt.mode == "captcha" && !errors.Is(err, errCaptcha) {
				t.Error("CAPTCHA challenge is missing its error sentinel")
			}
		})
	}
}

// Test the HTTP and WebSocket wire formats with net.Pipe so the suite can run
// in sandboxes where opening even a loopback listener is prohibited.
type loginTestListener struct {
	ctx      context.Context
	close    context.CancelFunc
	incoming chan net.Conn
}

func newLoginTestListener(parent context.Context) *loginTestListener {
	ctx, close := context.WithCancel(parent)
	return &loginTestListener{ctx, close, make(chan net.Conn)}
}

func (l *loginTestListener) Accept() (net.Conn, error) {
	select {
	case incoming := <-l.incoming:
		return incoming, nil
	case <-l.ctx.Done():
		return nil, net.ErrClosed
	}
}

func (l *loginTestListener) Addr() net.Addr { return &net.TCPAddr{} }

func (l *loginTestListener) Close() error {
	l.close()
	return nil
}

func (l *loginTestListener) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	client, server := net.Pipe()
	select {
	case l.incoming <- server:
		return client, nil
	case <-l.ctx.Done():
	case <-ctx.Done():
	}
	_ = client.Close()
	_ = server.Close()
	return nil, net.ErrClosed
}
