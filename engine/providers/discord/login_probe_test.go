//go:build discord_probe

package discord

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestAnonymousQRNegotiation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	got := false
	_, err := remoteLogin(ctx, func(qr string) { got = strings.HasPrefix(qr, "https://discord.com/ra/"); cancel() })
	if !got {
		t.Fatalf("no verified QR before cancellation: %v", err)
	}
}
