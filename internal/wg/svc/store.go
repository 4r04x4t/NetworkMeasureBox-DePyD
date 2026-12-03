//go:build !router

package svc

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"nmb/internal/wg/register"
	"nmb/internal/wg/wgkey"
)

// File names in the service's folder.
const (
	fileKey      = "server.key"
	filePeers    = "peers.json"
	fileSettings = "settings.json"
	maxSmall     = 4 << 10
)

// Store is the service's own folder (0700; every file 0600 from creation, N13-R11).
type Store struct{ Dir string }

func (s Store) path(name string) string { return filepath.Join(s.Dir, name) }

// ServerKey reads the private key; ok is false when there is none yet.
func (s Store) ServerKey() (wgkey.Key, bool, error) {
	b, err := readFile(s.path(fileKey), maxSmall)
	if errors.Is(err, fs.ErrNotExist) {
		return wgkey.Key{}, false, nil
	}
	if err != nil {
		return wgkey.Key{}, false, err
	}
	k, err := wgkey.Parse(strings.TrimSpace(string(b)))
	if err != nil {
		return wgkey.Key{}, false, err
	}
	return k, true, nil
}

// SaveServerKey writes the private key (one line).
func (s Store) SaveServerKey(k wgkey.Key) error {
	return writeAtomic(s.path(fileKey), []byte(k.Reveal()+"\n"))
}

// Peers reads the register: missing is empty, anything wrong is register.ErrInvalid (N13-R5).
func (s Store) Peers() ([]register.Peer, error) {
	b, err := readFile(s.path(filePeers), register.MaxFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, register.ErrInvalid
	}
	return register.Parse(b)
}

// SavePeers writes the register.
func (s Store) SavePeers(p []register.Peer) error {
	b, err := register.Marshal(p)
	if err != nil {
		return err
	}
	return writeAtomic(s.path(filePeers), b)
}

// Settings reads the settings (defaults when missing or broken).
func (s Store) Settings() Settings {
	b, err := readFile(s.path(fileSettings), maxSmall)
	if err != nil {
		return Defaults()
	}
	return parseSettings(b)
}

// SaveSettings writes the settings.
func (s Store) SaveSettings(v Settings) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return writeAtomic(s.path(fileSettings), b)
}

func readFile(p string, most int64) ([]byte, error) {
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW, 0) // #nosec G304 -- fixed names in the service's own folder
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, most+1))
	if err == nil && int64(len(b)) > most {
		err = errors.New("too large")
	}
	return b, err
}

// writeAtomic writes a temporary file created 0600 with O_EXCL|O_NOFOLLOW, then renames it.
func writeAtomic(p string, b []byte) error {
	tmp := p + ".tmp"
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600) // #nosec G304 -- fixed names in the service's own folder
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, p)
}
