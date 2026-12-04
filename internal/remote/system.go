//go:build !router

package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The machine's fixed places.
const (
	WantFile    = "/var/lib/nmbd/remote/want"
	StateDir    = "/var/lib/nmb-remote" // the helper's StateDirectory (0755): status 0644, pending 0600
	confDir     = "/etc/ssh/sshd_config.d"
	dropinName  = "01-nmb.conf"
	serverBin   = "/usr/sbin/sshd"
	systemctl   = "/usr/bin/systemctl"
	passwdFile  = "/etc/passwd"
	readMax     = 64 << 10
	runTimeout  = 20 * time.Second
	statusName  = "status.json"
	pendingName = "pending.json"
)

// The base's units, in the order they are looked for.
var serviceUnits, socketUnit = []string{"ssh.service", "sshd.service"}, "ssh.socket"

// Machine is the real System: fixed programs, fixed arguments, no shell, an empty environment.
type Machine struct {
	unit   string // the service unit found, "" none
	socket bool
}

// NewMachine finds the base's units.
func NewMachine() *Machine {
	m := &Machine{}
	for _, u := range serviceUnits {
		if loaded(u) {
			m.unit = u
			break
		}
	}
	m.socket = loaded(socketUnit)
	return m
}

func run(prog string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), runTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, prog, args...) // #nosec G204 -- fixed absolute programs and arguments
	cmd.Env, cmd.Dir = []string{}, "/"
	var out bytes.Buffer
	cmd.Stdout = &limited{w: &out, n: readMax}
	err := cmd.Run()
	return out.Bytes(), err
}

type limited struct {
	w io.Writer
	n int
}

func (l *limited) Write(p []byte) (int, error) {
	k := min(len(p), l.n)
	l.n -= k
	_, _ = l.w.Write(p[:k])
	return len(p), nil
}

func show(unit, prop string) string {
	b, _ := run(systemctl, "show", "-p", prop, "--value", unit)
	return strings.TrimSpace(string(b))
}

func loaded(unit string) bool { return show(unit, "LoadState") == "loaded" }

// Accounts reads the passwd file: uid 0 or 1000..59999, a login shell, an absolute home.
func (m *Machine) Accounts() ([]Account, error) {
	b, err := readBounded(passwdFile)
	if err != nil {
		return nil, err
	}
	return ParsePasswd(b), nil
}

// ParsePasswd gives the login-capable accounts of a passwd file.
func ParsePasswd(b []byte) []Account {
	var out []Account
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Split(line, ":")
		if len(f) != 7 {
			continue
		}
		uid, err := strconv.Atoi(f[2])
		shell := filepath.Base(f[6])
		if err != nil || !(uid == 0 || uid >= 1000 && uid < 60000) || shell == "nologin" || shell == "false" || f[6] == "" ||
			!filepath.IsAbs(f[5]) || !nameOK(f[0]) {
			continue
		}
		out = append(out, Account{Name: f[0], Home: filepath.Clean(f[5])})
	}
	return out
}

func nameOK(s string) bool {
	if s == "" || len(s) > 32 || s[0] == '-' {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.') {
			return false
		}
	}
	return true
}

// Effective asks the server for its effective settings for user (from the loopback).
func (m *Machine) Effective(user string) (Effective, error) {
	if !nameOK(user) {
		return nil, errors.New("remote: bad user name")
	}
	b, err := run(serverBin, "-T", "-C", "user="+user+",host=localhost,addr=127.0.0.1")
	if err != nil {
		return nil, err
	}
	return ParseEffective(b), nil
}

// ParseEffective reads "key value" lines; only the keys the helper uses are kept.
func ParseEffective(b []byte) Effective {
	e := Effective{}
	for _, line := range strings.Split(string(b), "\n") {
		k, v, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch k = strings.ToLower(k); k {
		case "passwordauthentication", "kbdinteractiveauthentication", "permitrootlogin", "authorizedkeysfile", "allowusers", "denyusers":
			if e[k] != "" && (k == "allowusers" || k == "denyusers") {
				e[k] += " " + strings.TrimSpace(v)
			} else {
				e[k] = strings.TrimSpace(v)
			}
		}
	}
	return e
}

// Test is sshd -t.
func (m *Machine) Test() error { _, err := run(serverBin, "-t"); return err }

func dropinPath() string { return filepath.Join(confDir, dropinName) }

// DropinPresent reports the drop-in with exactly the fixed content.
func (m *Machine) DropinPresent() bool {
	b, err := readBounded(dropinPath())
	return err == nil && string(b) == Dropin
}

// WriteDropin writes the fixed content atomically into the root-owned folder.
func (m *Machine) WriteDropin() error {
	fi, err := os.Lstat(confDir)
	if err != nil || !fi.IsDir() {
		return errors.New("remote: no drop-in folder")
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); !ok || st.Uid != 0 || fi.Mode().Perm()&0o022 != 0 {
		return errors.New("remote: the drop-in folder is not root's")
	}
	return writeAtomic(dropinPath(), []byte(Dropin), 0o644)
}

// RemoveDropin removes the drop-in.
func (m *Machine) RemoveDropin() error {
	if err := os.Remove(dropinPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// ReadKeys reads a keys file without following a link.
func (m *Machine) ReadKeys(p string) ([]byte, error) { return readBounded(p) }

// UnitFound reports a service unit of the base.
func (m *Machine) UnitFound() bool { return m.unit != "" }

// Running reports the service or its socket active.
func (m *Machine) Running() bool {
	if m.unit == "" {
		return false
	}
	return show(m.unit, "ActiveState") == "active" || m.socket && show(socketUnit, "ActiveState") == "active"
}

// Enable starts the server and keeps it at boot (the socket where the base uses one).
func (m *Machine) Enable() error {
	if m.unit == "" {
		return errors.New("remote: no unit")
	}
	u := m.unit
	if m.socket {
		u = socketUnit
	}
	_, err := run(systemctl, "enable", "--now", u)
	return err
}

// Disable stops the server and its socket and keeps them off at boot.
func (m *Machine) Disable() error {
	if m.unit == "" {
		return errors.New("remote: no unit")
	}
	if m.socket {
		if _, err := run(systemctl, "disable", "--now", socketUnit); err != nil {
			return err
		}
	}
	_, err := run(systemctl, "disable", "--now", m.unit)
	return err
}

// Reload makes a running server read the drop-in.
func (m *Machine) Reload() error {
	if show(m.unit, "ActiveState") != "active" {
		return nil
	}
	_, err := run(systemctl, "try-reload-or-restart", m.unit)
	return err
}

func readBounded(p string) ([]byte, error) {
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW, 0) // #nosec G304 -- fixed places, or a keys file sshd names
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, readMax+1))
	if err != nil || len(b) > readMax {
		return nil, errors.New("remote: file too large")
	}
	return b, nil
}

func writeAtomic(p string, b []byte, mode os.FileMode) error {
	tmp := p + ".tmp"
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, mode) // #nosec G304 -- fixed places
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(mode); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// ReadWant reads nmbd's request (nil when there is none).
func ReadWant() []byte {
	b, err := readBounded(WantFile)
	if err != nil {
		return nil
	}
	return b
}

// FileStore keeps the helper's files in a root folder.
type FileStore struct{ Dir string }

// LoadPending reads the pending change.
func (s FileStore) LoadPending() (Pending, bool) {
	b, err := readBounded(filepath.Join(s.Dir, pendingName))
	var p Pending
	if err != nil || json.Unmarshal(b, &p) != nil || !IDOK(p.ID) {
		return Pending{}, false
	}
	return p, true
}

// SavePending writes it (0600).
func (s FileStore) SavePending(p Pending) error {
	b, _ := json.Marshal(p)
	return writeAtomic(filepath.Join(s.Dir, pendingName), b, 0o600)
}

// ClearPending removes it.
func (s FileStore) ClearPending() error {
	if err := os.Remove(filepath.Join(s.Dir, pendingName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// LoadStatus reads the last status.
func (s FileStore) LoadStatus() Status {
	st, _ := ReadStatus(filepath.Join(s.Dir, statusName))
	return st
}

// SaveStatus writes it (0644: nmbd reads it).
func (s FileStore) SaveStatus(st Status) error {
	b, _ := json.Marshal(st)
	return writeAtomic(filepath.Join(s.Dir, statusName), b, 0o644)
}

// StatusFile is where nmbd reads the status.
func StatusFile() string { return filepath.Join(StateDir, statusName) }

// ReadStatus reads a status file.
func ReadStatus(p string) (Status, error) {
	b, err := readBounded(p)
	var st Status
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return Status{}, err
	}
	return st, nil
}
