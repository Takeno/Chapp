package telegram

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"chapp/core"
	"github.com/gotd/td/tgerr"
)

const testAPIHash = "0123456789abcdef0123456789abcdef"

func setBuildCredentials(t *testing.T, id, hash string) {
	t.Helper()
	previousID, previousHash := buildAPIID, buildAPIHash
	buildAPIID, buildAPIHash = id, hash
	t.Cleanup(func() { buildAPIID, buildAPIHash = previousID, previousHash })
}

func TestUnconfiguredBuildIgnoresRuntimeCredentials(t *testing.T) {
	setBuildCredentials(t, "", "")
	t.Setenv("TELEGRAM_API_ID", "42")
	t.Setenv("TELEGRAM_API_HASH", testAPIHash)
	dir := filepath.Join(t.TempDir(), "telegram")
	provider := New(dir)
	var events []core.Event
	err := provider.Run(context.Background(), func(event core.Event) { events = append(events, event) })
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Provider != "telegram" || events[0].Status == nil || events[0].Status.State != "unconfigured" ||
		events[0].Status.Challenge != "" || !strings.Contains(events[0].Status.Detail, ".env.local") {
		t.Fatalf("expected incomplete build status, got %+v", events)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unconfigured provider touched session directory: %v", err)
	}
}

func TestConfiguredBuildAsksForPhoneFirst(t *testing.T) {
	setBuildCredentials(t, "42", testAPIHash)
	provider := New(t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var states []string
	emit := func(event core.Event) {
		states = append(states, event.Status.State)
		if event.Status.State == "auth" {
			if event.Status.Challenge != "phone" {
				t.Fatalf("first input was %q, want phone", event.Status.Challenge)
			}
			cancel()
		}
	}
	_, err := openConnection(ctx, emit, func(ctx context.Context, creds apiCredentials) (*connection, error) {
		if creds.id != 42 || creds.hash != testAPIHash {
			t.Fatal("connection did not receive the build credentials")
		}
		return nil, provider.signIn(ctx, nil, emit)
	})
	if !errors.Is(err, context.Canceled) || strings.Join(states, ",") != "connecting,auth" {
		t.Fatalf("got states %v and error %v", states, err)
	}
	if err := provider.Auth(context.Background(), "+39000000000"); err == nil {
		t.Fatal("accepted input after the phone prompt was canceled")
	}
}

func TestMalformedBuildCredentialsDoNotStartConnection(t *testing.T) {
	for _, test := range []struct{ name, hash string }{
		{"short", "0123456789abcdef"},
		{"long", strings.Repeat("a", 64)},
		{"non-hexadecimal", strings.Repeat("g", 32)},
	} {
		t.Run(test.name, func(t *testing.T) {
			setBuildCredentials(t, "42", test.hash)
			var status *core.Status
			_, err := openConnection(context.Background(), func(event core.Event) { status = event.Status }, func(context.Context, apiCredentials) (*connection, error) {
				t.Fatal("started a connection using an invalid build")
				return nil, nil
			})
			if err != nil || status == nil || status.State != "error" || strings.Contains(status.Detail, test.hash) {
				t.Fatalf("unexpected malformed build status %+v, error %v", status, err)
			}
		})
	}
}

func TestRejectedBuildCredentialsReportErrorWithoutSecrets(t *testing.T) {
	setBuildCredentials(t, "42", testAPIHash)
	var status *core.Status
	_, err := openConnection(context.Background(), func(event core.Event) { status = event.Status }, func(context.Context, apiCredentials) (*connection, error) {
		return nil, tgerr.New(400, "API_ID_INVALID")
	})
	if err != nil || status == nil || status.State != "error" || !strings.Contains(status.Detail, ".env.local") || strings.Contains(status.Detail, testAPIHash) {
		t.Fatalf("unexpected rejected build status %+v, error %v", status, err)
	}
}
