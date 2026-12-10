// chapp bridges stdio to the daemon without loading either provider SDK.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"chapp/host/internal/profile"
)

func connect(p profile.Profile) (net.Conn, error) {
	conn, err := net.Dial("unix", p.Socket())
	if err == nil {
		// A resident daemon can outlive an app update. Negotiate on a separate
		// connection so buffered control responses cannot corrupt the UI stream.
		defer conn.Close()
		info, err := control(conn, "info")
		if err != nil {
			return nil, err
		}
		if info.Mode != p.Mode || info.PID <= 0 {
			return nil, errors.New("Profilo IPC inatteso")
		}
		sameConfig := p.Mode == "demo" || info.BuildConfig == profile.BuildConfig
		if info.Protocol > profile.ProtocolVersion || (info.Protocol == profile.ProtocolVersion && sameConfig) {
			return net.Dial("unix", p.Socket())
		}
		if _, err = control(conn, "stop"); err != nil {
			return nil, err
		}
		if err = waitForShutdown(p.Dir); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ECONNREFUSED) {
		return nil, err
	}
	// Start a resident process on demand; competing launches are serialized by its lock.
	if err = os.MkdirAll(p.Dir, 0700); err != nil {
		return nil, err
	}
	logPath := filepath.Join(p.Dir, "engine.log")
	file, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(filepath.Join(filepath.Dir(exe), "chappd"))
	cmd.Stdout, cmd.Stderr = file, file
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	go cmd.Wait()
	for range 100 {
		conn, err = net.Dial("unix", p.Socket())
		if err == nil {
			return conn, nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return nil, fmt.Errorf("avvio engine fallito (vedi %s): %w", logPath, err)
}

func bridge(p profile.Profile) error {
	conn, err := connect(p)
	if err != nil {
		return err
	}
	defer conn.Close()
	go func() {
		_, _ = io.Copy(conn, os.Stdin)
		// Half-close so piped single commands can still read their final response.
		_ = conn.(*net.UnixConn).CloseWrite()
	}()
	_, err = io.Copy(os.Stdout, conn)
	return err
}

func run() error {
	p, err := profile.Load()
	if err != nil {
		return err
	}
	if len(os.Args) != 2 {
		return errors.New("uso: chapp ipc | stop")
	}
	switch os.Args[1] {
	case "ipc":
		return bridge(p)
	case "stop":
		return stopDaemon(p)
	default:
		return errors.New("comando sconosciuto")
	}
}

func main() {
	syscall.Umask(0077)
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func stopDaemon(p profile.Profile) error {
	conn, err := net.Dial("unix", p.Socket())
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err = control(conn, "stop"); err != nil {
		return err
	}
	return waitForShutdown(p.Dir)
}

type daemonInfo struct {
	PID, Protocol     int
	Mode, BuildConfig string
}

func control(conn net.Conn, method string) (daemonInfo, error) {
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	if err := json.NewEncoder(conn).Encode(map[string]string{"id": method, "method": method}); err != nil {
		return daemonInfo{}, err
	}
	decoder := json.NewDecoder(conn)
	for {
		var reply struct {
			ID, Error string
			Result    daemonInfo
		}
		if err := decoder.Decode(&reply); err != nil {
			return daemonInfo{}, err
		}
		if reply.ID != method {
			continue
		}
		if reply.Error != "" {
			return daemonInfo{}, errors.New(reply.Error)
		}
		return reply.Result, nil
	}
}

// The socket disappears at the start of shutdown. Wait for the session databases
// to close and the lifetime lock to release before a caller restarts the daemon.
func waitForShutdown(dir string) error {
	file, err := os.Open(filepath.Join(dir, "engine.lock"))
	if err != nil {
		return err
	}
	defer file.Close()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		err = syscall.Flock(int(file.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
		if err == nil {
			return nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return err
		}
		time.Sleep(50 * time.Millisecond)
	}
	return errors.New("Arresto ancora in corso")
}
