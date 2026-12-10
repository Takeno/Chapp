package main

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"sync"
	"time"

	"chapp/core"
	"chapp/host/internal/profile"
)

type reply struct {
	ID     string `json:"id"`
	Result any    `json:"result,omitempty"`
	Error  string `json:"error,omitempty"`
}

type incomingEvent struct {
	Event string `json:"event"`
	core.IncomingMessage
}

func acceptClients(ctx context.Context, stop context.CancelFunc, listener net.Listener, engine *core.Engine) error {
	var clients sync.WaitGroup
	defer clients.Wait()
	go func() { <-ctx.Done(); listener.Close() }()
	for {
		client, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			stop()
			return err
		}
		clients.Go(func() { serveClient(ctx, stop, client, engine) })
	}
}

func serveClient(parent context.Context, stop context.CancelFunc, conn net.Conn, engine *core.Engine) {
	ctx, cancel := context.WithCancel(parent)
	updates, unsubscribe := engine.Subscribe()
	incoming, incomingDone, unsubscribeIncoming := engine.SubscribeIncoming()
	var background, requests sync.WaitGroup
	foreground := false
	context.AfterFunc(ctx, func() { conn.Close() })
	defer func() {
		cancel()
		conn.Close()
		unsubscribeIncoming()
		unsubscribe()
		requests.Wait()
		background.Wait()
		if foreground {
			engine.Foreground(parent, false)
		}
	}()
	var writer sync.Mutex
	write := func(value any) error {
		writer.Lock()
		defer writer.Unlock()
		conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		return json.NewEncoder(conn).Encode(value)
	}
	background.Go(func() {
		defer cancel()
		for {
			select {
			case <-ctx.Done():
				return
			case <-incomingDone:
				return
			case message, open := <-incoming:
				if !open || write(incomingEvent{Event: "incoming", IncomingMessage: message}) != nil {
					return
				}
			case <-updates:
				if write(map[string]string{"event": "changed"}) != nil {
					return
				}
			}
		}
	})
	slots := make(chan struct{}, 64)
	handle := func(req core.Request) error {
		timeout := 45 * time.Second
		if req.Method == "media" || req.Method == "sendMedia" {
			timeout = 2 * time.Minute
		}
		op, finish := context.WithTimeout(ctx, timeout)
		result, err := engine.Handle(op, req)
		finish()
		response := reply{ID: req.ID, Result: result}
		if err != nil {
			response.Error = err.Error()
			response.Result = nil
		}
		return write(response)
	}
	reader := bufio.NewScanner(conn)
	reader.Buffer(make([]byte, 4096), 128*1024)
	for reader.Scan() {
		var req core.Request
		if err := json.Unmarshal(reader.Bytes(), &req); err != nil || req.ID == "" {
			if write(reply{ID: req.ID, Error: "Richiesta JSON non valida"}) != nil {
				return
			}
			continue
		}
		if req.Method == "foreground" && req.Active != nil {
			if foreground != *req.Active {
				foreground = *req.Active
				engine.Foreground(ctx, foreground)
			}
			if write(reply{ID: req.ID, Result: struct{}{}}) != nil {
				return
			}
			continue
		}
		if req.Method == "info" {
			info := map[string]any{
				"pid": os.Getpid(), "mode": engine.Mode,
				"protocol": profile.ProtocolVersion, "buildConfig": profile.BuildConfig,
			}
			if write(reply{ID: req.ID, Result: info}) != nil {
				return
			}
			continue
		}
		if req.Method == "stop" {
			write(reply{ID: req.ID, Result: struct{}{}})
			stop()
			return
		}
		// Slow requests must not block activity and other conversations.
		// Core serializes mute writes to the same conversation.
		if req.Method == "avatar" || req.Method == "media" || req.Method == "sendMedia" || req.Method == "sendSticker" || req.Method == "refreshReactions" || req.Method == "recoverSticker" || req.Method == "setMute" {
			select {
			case slots <- struct{}{}:
				requests.Go(func() {
					defer func() { <-slots }()
					if handle(req) != nil {
						cancel()
					}
				})
			default:
				if write(reply{ID: req.ID, Error: "Troppi trasferimenti in corso. Riprova tra poco."}) != nil {
					return
				}
			}
			continue
		}
		if handle(req) != nil {
			return
		}
	}
	if reader.Err() == nil {
		// The CLI can close its write half after its last request and keep
		// reading. Give those requests time to send their responses.
		requests.Wait()
	}
}
