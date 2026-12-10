package telegram

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"chapp/core"
	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram/user"
	"github.com/gotd/td/tg"
)

func TestChatIDRoundTrip(t *testing.T) {
	for _, test := range []struct {
		peer tg.PeerClass
		want string
	}{
		{&tg.PeerUser{UserID: 4500000123}, "user:4500000123"},
		{&tg.PeerChat{ChatID: 4500000123}, "chat:4500000123"},
		{&tg.PeerChannel{ChannelID: 4500000123}, "channel:4500000123"},
	} {
		if got := chatID(test.peer); got != test.want {
			t.Errorf("chatID(%v) = %q, want %q", test.peer, got, test.want)
		}
		peer := parseChatID(test.want)
		if got := chatID(peer); got != test.want {
			t.Errorf("parseChatID(%q) gave peer %v", test.want, peer)
		}
	}
	for _, invalid := range []string{"user:0", "chat:-1", "user:+123", "chat:0123", "foo:123", "123"} {
		if parsed := parseChatID(invalid); parsed != nil {
			t.Errorf("parseChatID(%q) = %v, want nil", invalid, parsed)
		}
	}
}

func TestAuthDeliversOneResponseAndPreservesPassword(t *testing.T) {
	provider := New(t.TempDir())
	events := make(chan core.Event, 2)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan string, 1)
	go func() {
		value, _ := provider.prompt(ctx, func(event core.Event) { events <- event }, "password", "Telegram password")
		result <- value
	}()
	if event := <-events; event.Status.State != "auth" || event.Status.Challenge != "password" {
		t.Fatalf("unexpected auth event %+v", event.Status)
	}
	if err := provider.Auth(ctx, " pass word "); err != nil {
		t.Fatal(err)
	}
	if received := <-result; received != " pass word " {
		t.Fatalf("got %q", received)
	}
	if err := provider.Auth(ctx, "duplicate"); err == nil {
		t.Fatal("accepted duplicate response")
	}
}

func TestAuthPromptHonorsCancellation(t *testing.T) {
	provider := New(t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	_, err := provider.prompt(ctx, func(core.Event) { cancel() }, "phone", "Telegram phone")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("prompt error = %v, want context cancellation", err)
	}
	if err := provider.Auth(context.Background(), "+1234567890"); err == nil {
		t.Fatal("accepted an answer after the prompt was canceled")
	}
}

func TestSessionPersistsPrivatelyAndReplacesOldValue(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "telegram")
	if err := prepareDirectory(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, user.SessionFile)
	file := sessionFile(path)
	if _, err := file.LoadSession(ctx); !errors.Is(err, session.ErrNotFound) {
		t.Fatalf("missing session returned %v", err)
	}
	for _, value := range []string{"original session", "updated session"} {
		if err := file.StoreSession(ctx, []byte(value)); err != nil {
			t.Fatal(err)
		}
		data, err := sessionFile(path).LoadSession(ctx)
		if err != nil || string(data) != value {
			t.Fatalf("loaded %q, got error %v", data, err)
		}
	}
	for name, want := range map[string]os.FileMode{dir: 0700, path: 0600} {
		info, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		if actual := info.Mode().Perm(); actual != want {
			t.Errorf("permissions of %q are %o, want %o", name, actual, want)
		}
	}
}

func TestSendAcknowledgementUsesNativeDestinationAndRandomID(t *testing.T) {
	result := &tg.UpdatesCombined{Date: 300, Updates: []tg.UpdateClass{
		&tg.UpdateMessageID{ID: 11, RandomID: 80},
		&tg.UpdateMessageID{ID: 22, RandomID: 81},
		&tg.UpdateNewChannelMessage{Message: &tg.Message{ID: 22, PeerID: &tg.PeerChannel{ChannelID: 9}, Date: 100}},
		&tg.UpdateNewChannelMessage{Message: &tg.Message{ID: 22, PeerID: &tg.PeerChannel{ChannelID: 4}, Date: 200}},
	}}
	if id, date, _ := sentMessageDetails(result, "channel:4", 81); id != 22 || date != 200 {
		t.Errorf("acknowledgement yielded id %d, date %d", id, date)
	}
	if id, date, _ := sentMessageDetails(&tg.UpdateShortSentMessage{ID: 42, Date: 123}, "chat:4", 81); id != 42 || date != 123 {
		t.Errorf("short acknowledgement yielded id %d, date %d", id, date)
	}
}
