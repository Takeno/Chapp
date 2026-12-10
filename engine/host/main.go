// chappd owns the protocol sessions and the SQLite cache.
package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"chapp/core"
	"chapp/core/demo"
	"chapp/discord"
	"chapp/host/internal/profile"
	"chapp/telegram"
	"chapp/whatsapp"
)

func serve(p profile.Profile) error {
	if err := os.MkdirAll(p.Dir, 0700); err != nil {
		return err
	}
	// The lifetime lock ensures only its owner can remove a stale socket.
	lock, err := os.OpenFile(filepath.Join(p.Dir, "engine.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("profilo già in uso: %w", err)
	}
	if err = os.Remove(p.Socket()); err != nil && !os.IsNotExist(err) {
		return err
	}
	store, err := core.OpenStore(p.Dir)
	if err != nil {
		return err
	}
	defer store.Close()
	providers := map[string]core.Provider{}
	if p.Mode == "demo" {
		if err := demo.Seed(store, time.Now()); err != nil {
			return err
		}
		providers["telegram"] = demo.New()
		providers["whatsapp"] = demo.New()
	} else {
		providers["discord"] = discord.New(filepath.Join(p.Dir, "discord"))
		providers["telegram"] = telegram.New(filepath.Join(p.Dir, "telegram"))
		providers["whatsapp"] = whatsapp.New(filepath.Join(p.Dir, "whatsapp"))
	}
	listener, err := net.Listen("unix", p.Socket())
	if err != nil {
		return err
	}
	defer listener.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	engine := core.New(p.Mode, store, providers)
	engine.Start(ctx)
	err = acceptClients(ctx, stop, listener, engine)
	stop()
	engine.Wait()
	return err
}

func main() {
	syscall.Umask(0077)
	p, err := profile.Load()
	if err == nil {
		err = serve(p)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
