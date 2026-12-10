//go:build discord_keychain_probe && darwin && cgo

package discord

import "testing"

// Use a disposable profile and synthetic values, never the live Keychain item.
func TestIsolatedKeychainRoundTrip(t *testing.T) {
	k := keychain(t.TempDir())
	if got, err := k.Load(); err != nil || got != "" {
		t.Fatalf("unexpected initial state: %v", err)
	}
	t.Cleanup(func() {
		if err := k.Delete(); err != nil {
			t.Error(err)
		}
	})
	for _, value := range []string{"chapp-test", "updated-chapp-test"} {
		if err := k.Save(value); err != nil {
			t.Fatal(err)
		}
		if got, err := k.Load(); err != nil || got != value {
			t.Fatalf("read after save failed: %v", err)
		}
	}
	if err := k.Delete(); err != nil {
		t.Fatal(err)
	}
	if got, err := k.Load(); err != nil || got != "" {
		t.Fatalf("read after delete failed: %v", err)
	}
}
