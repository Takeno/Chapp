package discord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

const fakeGatewayToken = "fake-token-for-a-local-test"

func TestGatewayDispatchAndHeartbeat(t *testing.T) {
	const ready = `{"user":{"id":"1"},"relationships":[{"id":"2","type":1}],"private_channels":[{"id":"3","type":1}]}`
	events := []string{
		"READY", "RELATIONSHIP_ADD", "RELATIONSHIP_UPDATE", "RELATIONSHIP_REMOVE",
		"CHANNEL_CREATE", "CHANNEL_UPDATE", "CHANNEL_DELETE", "MESSAGE_CREATE", "MESSAGE_UPDATE", "TYPING_START",
		"MESSAGE_REACTION_ADD", "MESSAGE_REACTION_REMOVE", "MESSAGE_REACTION_REMOVE_ALL", "MESSAGE_REACTION_REMOVE_EMOJI",
		"USER_REQUIRED_ACTION_UPDATE",
	}
	filtered := []string{"MESSAGE_CREATE", "CHANNEL_CREATE", "TYPING_START", "MESSAGE_REACTION_ADD",
		"MESSAGE_REACTION_REMOVE", "MESSAGE_REACTION_REMOVE_ALL", "MESSAGE_REACTION_REMOVE_EMOJI", "PRESENCE_UPDATE", "UNKNOWN_EVENT"}
	address := gatewayTestServer(t, func(ctx context.Context, conn *websocket.Conn) error {
		if err := identifyGatewayTestClient(ctx, conn, 1000); err != nil {
			return err
		}
		if err := sendGatewayTestFrame(ctx, conn, `{"op":1,"d":null}`); err != nil {
			return err
		}
		if err := expectGatewayTestHeartbeat(ctx, conn, "null", true); err != nil {
			return err
		}
		for i, event := range events {
			data := `{"id":"42"}`
			if event == "READY" {
				data = ready
			}
			if err := sendGatewayTestFrame(ctx, conn, fmt.Sprintf(`{"op":0,"t":%q,"s":%d,"d":%s}`, event, i+1, data)); err != nil {
				return err
			}
		}
		for i, event := range filtered {
			if err := sendGatewayTestFrame(ctx, conn, fmt.Sprintf(`{"op":0,"t":%q,"s":%d,"d":{"guild_id":"42"}}`, event, len(events)+i+1)); err != nil {
				return err
			}
		}
		if err := sendGatewayTestFrame(ctx, conn, `{"op":1,"d":null}`); err != nil {
			return err
		}
		if err := expectGatewayTestHeartbeat(ctx, conn, strconv.Itoa(len(events)+len(filtered)), true); err != nil {
			return err
		}
		return sendGatewayTestFrame(ctx, conn, `{"op":7,"d":null}`)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var got []string
	err := gatewayAt(ctx, address, fakeGatewayToken, func(event string, data json.RawMessage) error {
		got = append(got, event)
		if event == "READY" && string(data) != ready {
			t.Errorf("READY data = %s", data)
		}
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "reconnect") {
		t.Fatalf("expected reconnect error, got %v", err)
	}
	if !slices.Equal(got, events) {
		t.Fatalf("dispatch order = %v, want %v", got, events)
	}
}

func TestGatewayHeartbeatAcknowledgmentTimeout(t *testing.T) {
	address := gatewayTestServer(t, func(ctx context.Context, conn *websocket.Conn) error {
		if err := identifyGatewayTestClient(ctx, conn, 100); err != nil {
			return err
		}
		if err := expectGatewayTestHeartbeat(ctx, conn, "null", false); err != nil {
			return err
		}
		_, _, err := conn.Read(ctx)
		if err == nil || ctx.Err() != nil {
			return fmt.Errorf("expected heartbeat timeout to close the connection, got %v", err)
		}
		return nil
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err := gatewayAt(ctx, address, fakeGatewayToken, ignoreGatewayTestDispatch)
	if err == nil || !strings.Contains(err.Error(), "heartbeat acknowledgement") {
		t.Fatalf("expected heartbeat timeout, got %v", err)
	}
}

func TestGatewayKeepsHeartbeatAndDispatchOrderWhileReadyCallbackRuns(t *testing.T) {
	const burstSize = 100
	enteredReady := make(chan struct{})
	releaseReady := make(chan struct{})
	address := gatewayTestServer(t, func(ctx context.Context, conn *websocket.Conn) error {
		defer close(releaseReady)
		if err := identifyGatewayTestClient(ctx, conn, 1000); err != nil {
			return err
		}
		if err := sendGatewayTestFrame(ctx, conn, `{"op":0,"t":"READY","s":1,"d":{}}`); err != nil {
			return err
		}
		select {
		case <-enteredReady:
		case <-ctx.Done():
			return ctx.Err()
		}
		for i := 0; i < burstSize; i++ {
			if err := sendGatewayTestFrame(ctx, conn, fmt.Sprintf(`{"op":0,"t":"PRESENCE_UPDATE","s":%d,"d":{}}`, 2*i+2)); err != nil {
				return err
			}
			if err := sendGatewayTestFrame(ctx, conn, fmt.Sprintf(`{"op":0,"t":"MESSAGE_CREATE","s":%d,"d":{"id":%d}}`, 2*i+3, i)); err != nil {
				return err
			}
		}
		if err := sendGatewayTestFrame(ctx, conn, `{"op":1,"d":null}`); err != nil {
			return err
		}
		if err := expectGatewayTestHeartbeat(ctx, conn, "201", true); err != nil {
			return err
		}
		return sendGatewayTestFrame(ctx, conn, `{"op":7}`)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var got []int
	err := gatewayAt(ctx, address, fakeGatewayToken, func(event string, data json.RawMessage) error {
		if event == "READY" {
			close(enteredReady)
			select {
			case <-releaseReady:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		var message struct {
			ID int `json:"id"`
		}
		if event != "MESSAGE_CREATE" || json.Unmarshal(data, &message) != nil {
			return fmt.Errorf("unexpected dispatch %s", event)
		}
		got = append(got, message.ID)
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "reconnect") {
		t.Fatalf("expected reconnect error, got %v", err)
	}
	if len(got) != burstSize {
		t.Fatalf("got %d messages, want %d", len(got), burstSize)
	}
	for i, id := range got {
		if id != i {
			t.Fatalf("message %d arrived at index %d", id, i)
		}
	}
}

func TestGatewayCloseCodes(t *testing.T) {
	for _, test := range []struct {
		code websocket.StatusCode
		want error
	}{
		{4004, errUnauthorized},
		{4012, errRestricted},
		{4015, errRestricted},
		{4008, nil},
	} {
		t.Run(fmt.Sprint(test.code), func(t *testing.T) {
			address := gatewayTestServer(t, func(ctx context.Context, conn *websocket.Conn) error {
				if err := identifyGatewayTestClient(ctx, conn, 1000); err != nil {
					return err
				}
				return conn.Close(test.code, fakeGatewayToken)
			})
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			err := gatewayAt(ctx, address, fakeGatewayToken, ignoreGatewayTestDispatch)
			if err == nil || strings.Contains(err.Error(), fakeGatewayToken) {
				t.Fatalf("expected sanitized close error, got %v", err)
			}
			if test.want != nil {
				if !errors.Is(err, test.want) {
					t.Fatalf("close error = %v, want %v", err, test.want)
				}
			} else if errors.Is(err, errUnauthorized) || errors.Is(err, errRestricted) || !strings.Contains(err.Error(), "4008") {
				t.Fatalf("expected transient close error retaining only the code, got %v", err)
			}
		})
	}
}

func TestGatewayCancellation(t *testing.T) {
	identified := make(chan struct{})
	address := gatewayTestServer(t, func(ctx context.Context, conn *websocket.Conn) error {
		if err := identifyGatewayTestClient(ctx, conn, 300000); err != nil {
			return err
		}
		close(identified)
		for {
			if _, _, err := conn.Read(ctx); err != nil {
				return ctx.Err()
			}
		}
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- gatewayAt(ctx, address, fakeGatewayToken, ignoreGatewayTestDispatch) }()
	select {
	case <-identified:
	case <-time.After(5 * time.Second):
		t.Fatal("Gateway did not identify")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Gateway did not stop after cancellation")
	}
}

func TestGatewayInvalidFrame(t *testing.T) {
	address := gatewayTestServer(t, func(ctx context.Context, conn *websocket.Conn) error {
		if err := identifyGatewayTestClient(ctx, conn, 1000); err != nil {
			return err
		}
		return sendGatewayTestFrame(ctx, conn, fmt.Sprintf(`{"op":%q}`, fakeGatewayToken))
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err := gatewayAt(ctx, address, fakeGatewayToken, ignoreGatewayTestDispatch)
	if err == nil || !strings.Contains(err.Error(), "invalid packet") || strings.Contains(err.Error(), fakeGatewayToken) {
		t.Fatalf("expected sanitized protocol error, got %v", err)
	}
}

func TestGatewayRejectsOversizedFrame(t *testing.T) {
	address := gatewayTestServer(t, func(ctx context.Context, conn *websocket.Conn) error {
		if err := identifyGatewayTestClient(ctx, conn, 1000); err != nil {
			return err
		}
		err := sendGatewayTestFrame(ctx, conn, `{"op":0,"t":"READY","s":1,"d":"`+strings.Repeat("a", gatewayMaxRead)+`"}`)
		if websocket.CloseStatus(err) == websocket.StatusMessageTooBig {
			return nil
		}
		return err
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err := gatewayAt(ctx, address, fakeGatewayToken, func(string, json.RawMessage) error {
		t.Error("oversized frame was dispatched")
		return nil
	})
	if err == nil || ctx.Err() != nil {
		t.Fatalf("expected an immediate error for an oversized frame, got %v", err)
	}
}

func TestGatewayDispatchError(t *testing.T) {
	address := gatewayTestServer(t, func(ctx context.Context, conn *websocket.Conn) error {
		if err := identifyGatewayTestClient(ctx, conn, 1000); err != nil {
			return err
		}
		return sendGatewayTestFrame(ctx, conn, `{"op":0,"t":"READY","s":1,"d":{}}`)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err := gatewayAt(ctx, address, fakeGatewayToken, func(string, json.RawMessage) error {
		return fmt.Errorf("%s: %w", fakeGatewayToken, errRestricted)
	})
	if !errors.Is(err, errRestricted) || strings.Contains(err.Error(), fakeGatewayToken) {
		t.Fatalf("expected sanitized restricted error, got %v", err)
	}
}

func gatewayTestServer(t *testing.T, run func(context.Context, *websocket.Conn) error) string {
	t.Helper()
	result := make(chan error, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			result <- fmt.Errorf("accept websocket: %w", err)
			return
		}
		defer conn.CloseNow()
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		result <- run(ctx, conn)
	}))
	t.Cleanup(func() {
		server.Close()
		select {
		case err := <-result:
			if err != nil {
				t.Errorf("simulated Gateway: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("simulated Gateway did not finish")
		}
	})
	return "ws" + strings.TrimPrefix(server.URL, "http") + "/?v=10&encoding=json"
}

func sendGatewayTestFrame(ctx context.Context, conn *websocket.Conn, data string) error {
	return conn.Write(ctx, websocket.MessageText, []byte(data))
}

func identifyGatewayTestClient(ctx context.Context, conn *websocket.Conn, intervalMS int) error {
	if err := sendGatewayTestFrame(ctx, conn, fmt.Sprintf(`{"op":10,"d":{"heartbeat_interval":%d}}`, intervalMS)); err != nil {
		return err
	}
	_, raw, err := conn.Read(ctx)
	if err != nil {
		return err
	}
	var frame struct {
		Op   int `json:"op"`
		Data struct {
			Token      string            `json:"token"`
			Intents    json.RawMessage   `json:"intents"`
			Properties map[string]string `json:"properties"`
		} `json:"d"`
	}
	if err := json.Unmarshal(raw, &frame); err != nil {
		return err
	}
	if frame.Op != 2 || frame.Data.Token != fakeGatewayToken || frame.Data.Intents != nil {
		return errors.New("expected user Identify payload")
	}
	if frame.Data.Properties["os"] != "macOS" || frame.Data.Properties["browser"] != "Chapp" || frame.Data.Properties["device"] != "Chapp" {
		return errors.New("expected Chapp macOS identity")
	}
	return nil
}

func expectGatewayTestHeartbeat(ctx context.Context, conn *websocket.Conn, sequence string, acknowledge bool) error {
	for {
		_, raw, err := conn.Read(ctx)
		if err != nil {
			return err
		}
		var frame struct {
			Op   int             `json:"op"`
			Data json.RawMessage `json:"d"`
		}
		if err := json.Unmarshal(raw, &frame); err != nil {
			return err
		}
		if frame.Op != 1 {
			return fmt.Errorf("expected heartbeat, got opcode %d", frame.Op)
		}
		if acknowledge {
			if err := sendGatewayTestFrame(ctx, conn, `{"op":11}`); err != nil {
				return err
			}
		}
		if string(frame.Data) == sequence {
			return nil
		}
	}
}

func ignoreGatewayTestDispatch(string, json.RawMessage) error { return nil }
