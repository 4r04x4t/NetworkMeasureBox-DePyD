//go:build !router

package svc

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"nmb/internal/ovpn"
)

// File names in the service's folder (besides the PKI's, see package ovpn).
const (
	fileSettings = "settings.json"
	fileRegister = "clients.json"
	fileConf     = "server.conf"
	maxSmall     = 16 << 10
	maxRegister  = 512 << 10
	maxEntries   = 1000
)

// Client is one issued client certificate. Its private key is not here (owner Q3).
type Client struct {
	Name     string `json:"name"`
	Serial   string `json:"serial"` // hex
	Created  int64  `json:"created"`
	NotAfter int64  `json:"not_after"`
	Migrated bool   `json:"migrated,omitempty"` // imported from the Python box
}

// Revocation is one revoked serial (kept, so the CRL stays complete after a restart).
type Revocation struct {
	Serial string `json:"serial"`
	At     int64  `json:"at"`
}

// Register is clients.json.
type Register struct {
	Clients   []Client     `json:"clients"`
	Revoked   []Revocation `json:"revoked"`
	CRLNumber int64        `json:"crl_number"`
}

// ErrRegister is the error of an unreadable register: every change is refused then.
var ErrRegister = errors.New("ovpn: client register invalid")

// Store is the service's own folder (0700; every file 0600 from creation).
type Store struct{ Dir string }

func (s Store) path(name string) string { return filepath.Join(s.Dir, name) }

// Read reads a fixed file of the folder.
func (s Store) Read(name string) ([]byte, error) { return readFile(s.path(name), maxSmall) }

// Write writes a fixed file of the folder atomically.
func (s Store) Write(name string, b []byte) error { return writeAtomic(s.path(name), b) }

// Exists reports a fixed file.
func (s Store) Exists(name string) bool {
	_, err := os.Lstat(s.path(name))
	return err == nil
}

// Register reads clients.json: missing is empty; anything wrong is ErrRegister.
func (s Store) Register() (Register, error) {
	b, err := readFile(s.path(fileRegister), maxRegister)
	if errors.Is(err, fs.ErrNotExist) {
		return Register{}, nil
	}
	if err != nil {
		return Register{}, ErrRegister
	}
	var r Register
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if d.Decode(&r) != nil || len(r.Clients) > maxEntries || len(r.Revoked) > 4*maxEntries {
		return Register{}, ErrRegister
	}
	seen := map[string]bool{}
	for _, c := range r.Clients {
		if ovpn.CheckName(c.Name) != nil || seen[c.Name] || c.Serial == "" {
			return Register{}, ErrRegister
		}
		seen[c.Name] = true
	}
	return r, nil
}

// SaveRegister writes clients.json.
func (s Store) SaveRegister(r Register) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return writeAtomic(s.path(fileRegister), b)
}

// Settings reads the settings; missing or broken is the defaults with the server off.
func (s Store) Settings() ovpn.Settings {
	b, err := readFile(s.path(fileSettings), maxSmall)
	if err != nil {
		return ovpn.Defaults()
	}
	var v ovpn.Settings
	if json.Unmarshal(b, &v) != nil || v.Check() != nil {
		return ovpn.Defaults()
	}
	return v
}

// SaveSettings writes the settings (checked by the caller).
func (s Store) SaveSettings(v ovpn.Settings) error {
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
