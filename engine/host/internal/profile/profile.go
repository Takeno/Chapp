// Package profile locates the private socket and files for one engine instance.
package profile

import (
	"errors"
	"os"
	"path/filepath"
)

// Version 13 supports synced chat notification settings and local chat pins.
const ProtocolVersion = 14

// BuildConfig is the non-secret fingerprint shared by a matching client and daemon.
var BuildConfig string

type Profile struct{ Mode, Dir string }

func Load() (Profile, error) {
	mode := os.Getenv("CHAPP_MODE")
	if mode == "" {
		mode = "live"
	}
	if mode != "demo" && mode != "live" {
		return Profile{}, errors.New("CHAPP_MODE deve essere demo o live")
	}
	root := os.Getenv("CHAPP_DATA_DIR")
	if root == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return Profile{}, err
		}
		root = filepath.Join(base, "Chapp")
	}
	dir, err := filepath.Abs(filepath.Join(root, mode))
	return Profile{mode, dir}, err
}

func (p Profile) Socket() string { return filepath.Join(p.Dir, "engine.sock") }
