package profile

import (
	"path/filepath"
	"testing"
)

func TestLaunchModes(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CHAPP_DATA_DIR", root)
	for mode, want := range map[string]string{"": "live", "live": "live", "demo": "demo"} {
		t.Setenv("CHAPP_MODE", mode)
		p, err := Load()
		if err != nil || p.Mode != want || p.Dir != filepath.Join(root, want) {
			t.Fatalf("CHAPP_MODE=%q: profile=%+v err=%v", mode, p, err)
		}
	}
	t.Setenv("CHAPP_MODE", "typo")
	if _, err := Load(); err == nil {
		t.Fatal("invalid profile unexpectedly accepted")
	}
}
