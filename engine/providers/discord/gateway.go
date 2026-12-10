package discord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

const (
	discordGatewayAddress = "wss://gateway.discord.gg/?v=10&encoding=json"
	gatewayIOTimeout      = 10 * time.Second
	gatewayReadyTimeout   = 45 * time.Second
	gatewayMaxHeartbeat   = 5 * time.Minute
	gatewayMaxRead        = 8 << 20
	gatewayMaxWrite       = 4096
	gatewayDispatchBuffer = 256
	gatewayDispatchBytes  = 32 << 20
)

// https://docs.discord.com/developers/topics/opcodes-and-status-codes#gateway
const (
	gatewayOpDispatch       = 0
	gatewayOpHeartbeat      = 1
	gatewayOpIdentify       = 2
	gatewayOpReconnect      = 7
	gatewayOpInvalidSession = 9
	gatewayOpHello          = 10
	gatewayOpHeartbeatACK   = 11
)

type gatewayPacket struct {
	Op       *int            `json:"op"`
	Data     json.RawMessage `json:"d"`
	Sequence *int64          `json:"s"`
	Event    string          `json:"t"`
}

type gatewayIdentify struct {
	Token      string            `json:"token"`
	Properties map[string]string `json:"properties"`
}

type gatewayReadResult struct {
	packet gatewayPacket
	err    error
}

func gateway(ctx context.Context, token string, dispatch func(string, json.RawMessage) error) error {
	return gatewayAt(ctx, discordGatewayAddress, token, dispatch)
}

func gatewayAt(ctx context.Context, address, token string, dispatch func(string, json.RawMessage) error) error {
	conn, err := dialGateway(ctx, address)
	if err != nil {
		return err
	}
	defer conn.CloseNow()
	conn.SetReadLimit(gatewayMaxRead)

	helloCtx, cancelHello := context.WithTimeout(ctx, gatewayIOTimeout)
	hello, err := readGatewayPacket(helloCtx, conn)
	helloErr := helloCtx.Err()
	cancelHello()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if helloErr != nil {
		return errors.New("Discord gateway hello timed out")
	}
	if err != nil {
		return err
	}
	var helloData struct {
		HeartbeatMS int64 `json:"heartbeat_interval"`
	}
	if *hello.Op != gatewayOpHello || json.Unmarshal(hello.Data, &helloData) != nil ||
		helloData.HeartbeatMS <= 0 || helloData.HeartbeatMS > gatewayMaxHeartbeat.Milliseconds() {
		return errors.New("Discord gateway invalid hello")
	}

	// The personal-account Identify schema omits the bot-only intents field.
	// https://docs.discord.foundation/gateway/gateway-events#identify
	identify := gatewayIdentify{Token: token, Properties: map[string]string{
		"os": "macOS", "browser": "Chapp", "device": "Chapp",
	}}
	if err := writeGatewayPacket(ctx, conn, gatewayOpIdentify, identify); err != nil {
		return err
	}

	// Keep dispatch callbacks ordered while the protocol loop handles heartbeats.
	streamCtx, stopStream := context.WithCancel(ctx)
	events := make(chan gatewayPacket, gatewayDispatchBuffer)
	finished := make(chan struct{})
	var queuedBytes atomic.Int64
	var streamErr error
	go func() {
		defer close(finished)
		defer close(events)
		streamErr = streamGateway(streamCtx, conn, time.Duration(helloData.HeartbeatMS)*time.Millisecond, events, &queuedBytes)
	}()
	defer func() {
		stopStream()
		<-finished
	}()
	for event := range events {
		queuedBytes.Add(-int64(len(event.Data)))
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := dispatch(event.Event, event.Data); err != nil {
			switch {
			case ctx.Err() != nil:
				return ctx.Err()
			case errors.Is(err, errUnauthorized):
				return errUnauthorized
			case errors.Is(err, errRestricted):
				return errRestricted
			default:
				return errors.New("Discord gateway dispatch failed")
			}
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return streamErr
}

func dialGateway(ctx context.Context, address string) (*websocket.Conn, error) {
	transport := &http.Transport{MaxResponseHeaderBytes: 1 << 20}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	dialCtx, cancel := context.WithTimeout(ctx, gatewayIOTimeout)
	defer cancel()
	conn, response, err := websocket.Dial(dialCtx, address, &websocket.DialOptions{
		HTTPClient: client,
		HTTPHeader: http.Header{"User-Agent": {"Chapp/1.0 (macOS)"}},
	})
	if err == nil {
		return conn, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if response != nil {
		switch response.StatusCode {
		case http.StatusUnauthorized:
			return nil, errUnauthorized
		case http.StatusForbidden:
			return nil, errRestricted
		default:
			return nil, fmt.Errorf("Discord gateway handshake failed (HTTP %d)", response.StatusCode)
		}
	}
	return nil, errors.New("Discord gateway connection failed")
}

func streamGateway(ctx context.Context, conn *websocket.Conn, interval time.Duration, events chan<- gatewayPacket, queuedBytes *atomic.Int64) error {
	readCtx, stopReading := context.WithCancel(ctx)
	packets := make(chan gatewayReadResult)
	readFinished := make(chan struct{})
	go func() {
		defer close(readFinished)
		for {
			packet, err := readGatewayPacket(readCtx, conn)
			select {
			case packets <- gatewayReadResult{packet, err}:
			case <-readCtx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	defer func() {
		stopReading()
		conn.CloseNow()
		<-readFinished
	}()

	// Start with a randomized offset, then use the interval from HELLO.
	// https://docs.discord.com/developers/events/gateway#sending-heartbeats
	heartbeat := time.NewTimer(time.Duration(rand.Int64N(int64(interval))))
	defer heartbeat.Stop()
	readyTimer := time.NewTimer(gatewayReadyTimeout)
	defer readyTimer.Stop()
	readyTimeout := readyTimer.C
	var sequence *int64
	var ackTimer *time.Timer
	var ackTimeout <-chan time.Time
	ackError := errors.New("Discord gateway heartbeat acknowledgement timed out")
	defer func() {
		if ackTimer != nil {
			ackTimer.Stop()
		}
	}()
	sendHeartbeat := func() error {
		if err := writeGatewayPacket(ctx, conn, gatewayOpHeartbeat, sequence); err != nil {
			return err
		}
		// A server-requested heartbeat must not extend an outstanding ACK deadline.
		if ackTimeout == nil {
			if ackTimer == nil {
				ackTimer = time.NewTimer(interval)
			} else {
				ackTimer.Reset(interval)
			}
			ackTimeout = ackTimer.C
		}
		return nil
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-readyTimeout:
			return errors.New("Discord gateway ready timed out")
		case <-ackTimeout:
			return ackError
		case <-heartbeat.C:
			select {
			case <-ackTimeout:
				return ackError
			default:
			}
			if err := sendHeartbeat(); err != nil {
				return err
			}
			heartbeat.Reset(interval)
		case result := <-packets:
			if result.err != nil {
				return result.err
			}
			packet := result.packet
			switch *packet.Op {
			case gatewayOpDispatch:
				if packet.Sequence == nil || *packet.Sequence < 0 || packet.Event == "" || len(packet.Data) == 0 {
					return errors.New("Discord gateway invalid dispatch")
				}
				sequence = packet.Sequence
				if packet.Event == "READY" {
					readyTimer.Stop()
					readyTimeout = nil
				}
				if !isChappGatewayEvent(packet) {
					continue
				}
				size := int64(len(packet.Data))
				if queuedBytes.Add(size) > gatewayDispatchBytes {
					return errors.New("Discord gateway dispatch byte limit reached")
				}
				select {
				case events <- packet:
				default:
					return errors.New("Discord gateway dispatch queue full")
				}
			case gatewayOpHeartbeat:
				if err := sendHeartbeat(); err != nil {
					return err
				}
			case gatewayOpHeartbeatACK:
				if ackTimeout != nil {
					ackTimer.Stop()
					ackTimeout = nil
				}
			case gatewayOpReconnect:
				return errors.New("Discord gateway requested reconnect")
			case gatewayOpInvalidSession:
				return errors.New("Discord gateway invalid session")
			}
		}
	}
}

func isChappGatewayEvent(packet gatewayPacket) bool {
	switch packet.Event {
	case "READY", "RELATIONSHIP_ADD", "RELATIONSHIP_UPDATE", "RELATIONSHIP_REMOVE", "USER_REQUIRED_ACTION_UPDATE":
		return true
	case "CHANNEL_CREATE", "CHANNEL_UPDATE", "CHANNEL_DELETE", "MESSAGE_CREATE", "MESSAGE_UPDATE", "TYPING_START",
		"MESSAGE_REACTION_ADD", "MESSAGE_REACTION_REMOVE", "MESSAGE_REACTION_REMOVE_ALL", "MESSAGE_REACTION_REMOVE_EMOJI":
		var source struct {
			GuildID string `json:"guild_id"`
		}
		return json.Unmarshal(packet.Data, &source) == nil && source.GuildID == ""
	default:
		return false
	}
}

func readGatewayPacket(ctx context.Context, conn *websocket.Conn) (gatewayPacket, error) {
	var packet gatewayPacket
	messageType, payload, err := conn.Read(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return packet, ctx.Err()
		}
		switch status := websocket.CloseStatus(err); status {
		case 4004:
			return packet, errUnauthorized
		case websocket.StatusPolicyViolation, 4010, 4011, 4012, 4013, 4014, 4015:
			return packet, errRestricted
		case -1:
			return packet, errors.New("Discord gateway read failed")
		default:
			return packet, fmt.Errorf("Discord gateway closed (code %d)", status)
		}
	}
	if messageType != websocket.MessageText || json.Unmarshal(payload, &packet) != nil || packet.Op == nil {
		return packet, errors.New("Discord gateway invalid packet")
	}
	return packet, nil
}

func writeGatewayPacket(ctx context.Context, conn *websocket.Conn, op int, data any) error {
	payload, err := json.Marshal(struct {
		Op   int `json:"op"`
		Data any `json:"d"`
	}{op, data})
	if err != nil || len(payload) > gatewayMaxWrite {
		return errors.New("Discord gateway invalid outgoing packet")
	}
	writeCtx, cancel := context.WithTimeout(ctx, gatewayIOTimeout)
	defer cancel()
	if err := conn.Write(writeCtx, websocket.MessageText, payload); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("Discord gateway write failed")
	}
	return nil
}
