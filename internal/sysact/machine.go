//go:build !router

package sysact

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"nmb/internal/clock"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The machine's fixed places and programs.
const (
	WantFile   = "/var/lib/nmbd/sysact/want"
	StateDir   = "/var/lib/nmb-sysact" // the helper's StateDirectory (0755): results 0644
	systemctl  = "/usr/bin/systemctl"
	journalctl = "/usr/bin/journalctl"
	aptGet     = "/usr/bin/apt-get"
	dnf        = "/usr/bin/dnf"
	rpmOstree  = "/usr/bin/rpm-ostree"
	ostreeMark = "/run/ostree-booted"
	passwdFile = "/etc/passwd"
	readMax    = 64 << 10
	outMax     = 2 << 20
	runTimeout = 90 * time.Second
	// ooklaTimeout bounds one Ookla unit: the install unit's download is bounded at 120 s and
	// the unit itself at 3 min (TimeoutStartSec).
	ooklaTimeout = 4 * time.Minute
	lastName     = "last_id"
)

// Machine is the real System: fixed programs, arguments as lists, no shell, a fixed environment.
type Machine struct {
	// Exec runs one program with its arguments within the bound; nil is the real one. Tests
	// record the calls through it.
	Exec func(bound time.Duration, prog string, args ...string) ([]byte, int, error)
	// Clock bounds each real program run.
	Clock clock.Clock
}

func (m Machine) exec(bound time.Duration, prog string, args ...string) ([]byte, int, error) {
	if m.Exec != nil {
		return m.Exec(bound, prog, args...)
	}
	return m.runFor(bound, prog, args...)
}

func (m Machine) run(prog string, args ...string) ([]byte, int, error) {
	return m.runFor(runTimeout, prog, args...)
}

func (m Machine) runFor(bound time.Duration, prog string, args ...string) ([]byte, int, error) {
	ctx, cancel := m.Clock.WithTimeout(context.Background(), bound)
	defer cancel()
	cmd := exec.CommandContext(ctx, prog, args...) // #nosec G204 -- fixed absolute programs, allow-listed arguments
	cmd.Env, cmd.Dir = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C", "LC_ALL=C"}, "/"
	var out bytes.Buffer
	cmd.Stdout = &limited{w: &out, n: outMax}
	err := cmd.Run()
	code := 0
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	}
	return out.Bytes(), code, err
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

// Loaded reports a unit systemd knows.
func (m Machine) Loaded(unit string) bool {
	b, _, _ := m.run(systemctl, "show", "-p", "LoadState", "--value", "--", unit)
	return strings.TrimSpace(string(b)) == "loaded"
}

// Restart restarts one unit of the allow list.
func (m Machine) Restart(unit string) error {
	if !RestartUnitOK(unit) || unit == UnitAll {
		return ErrWant
	}
	_, _, err := m.run(systemctl, "restart", "--no-block", "--", unit)
	return err
}

// Reboot asks systemd for an orderly reboot.
func (m Machine) Reboot() error { _, _, err := m.run(systemctl, "reboot"); return err }

// Tasks lists the processes (the helper sees every one; nmbd sees only its own).
func (m Machine) Tasks() ([]Task, error) {
	b, _ := readBounded(passwdFile, readMax)
	return TasksFrom(os.DirFS("/proc"), ParsePasswd(b)), nil
}

// Journal reads one allow-listed unit's journal, or the boot's warnings and worse.
func (m Machine) Journal(unit string, lines int) ([]Line, error) {
	if !JournalUnitOK(unit) || lines < LinesMin || lines > LinesMax {
		return nil, ErrWant
	}
	args := []string{"--no-pager", "-q", "-o", "json", "--output-fields=MESSAGE,PRIORITY,_SYSTEMD_UNIT", "-n", strconv.Itoa(lines)}
	if unit == JournalSystem {
		args = append(args, "-b", "-p", "warning")
	} else {
		args = append(args, "-u", unit)
	}
	b, _, err := m.run(journalctl, args...)
	if err != nil {
		return nil, err
	}
	return ParseJournal(b, lines), nil
}

// Updates checks the base's package manager without changing anything and without the network
// (the helper's unit denies every address): the cached lists only.
func (m Machine) Updates() (Updates, error) {
	switch {
	case exists(ostreeMark) && exists(rpmOstree):
		b, _, err := m.run(rpmOstree, "status", "--json")
		if u, ok := ParseOstree(b); err == nil && ok {
			return u, nil
		}
		return Updates{Manager: "rpm-ostree"}, errors.New("sysact: rpm-ostree status unreadable")
	case exists(aptGet):
		b, _, err := m.run(aptGet, "-s", "-q", "-o", "Debug::NoLocking=true", "upgrade")
		if err != nil {
			return Updates{Manager: "apt"}, err
		}
		return ParseApt(b), nil
	case exists(dnf):
		b, code, err := m.run(dnf, "-q", "--cacheonly", "check-update")
		if err != nil && code != 100 {
			return Updates{Manager: "dnf"}, err
		}
		return ParseDnf(b), nil
	}
	return Updates{Manager: "none"}, nil
}

// OoklaInstall starts the fixed install unit and waits for it (a oneshot: systemctl returns
// when it has finished and fails when it failed), then enables and starts nmb-ookla.service.
// Nothing of the request reaches a command line.
func (m Machine) OoklaInstall() error {
	if _, _, err := m.exec(ooklaTimeout, systemctl, "start", "--", OoklaInstallUnit); err != nil {
		return err
	}
	_, _, err := m.exec(runTimeout, systemctl, "enable", "--now", "--", OoklaService)
	return err
}

// OoklaWithdraw stops and disables nmb-ookla.service, then runs the fixed withdraw unit
// (nmbd --ookla-withdraw: the program, its install record and the service's home removed).
func (m Machine) OoklaWithdraw() error {
	if _, _, err := m.exec(runTimeout, systemctl, "disable", "--now", "--", OoklaService); err != nil {
		return err
	}
	_, _, err := m.exec(ooklaTimeout, systemctl, "start", "--", OoklaWithdrawUnit)
	return err
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func readBounded(p string, max int) ([]byte, error) {
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW, 0) // #nosec G304 -- fixed places
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, int64(max)+1))
	if err != nil || len(b) > max {
		return nil, errors.New("sysact: file too large")
	}
	return b, nil
}

// ReadWant reads nmbd's request (nil when there is none).
func ReadWant() []byte {
	b, err := readBounded(WantFile, WantMax+1)
	if err != nil {
		return nil
	}
	return b
}

// FileStore keeps the helper's files in its folder.
type FileStore struct{ Dir string }

// LastID is the id of the last request handled.
func (s FileStore) LastID() string {
	b, _ := readBounded(filepath.Join(s.Dir, lastName), 64)
	return strings.TrimSpace(string(b))
}

// SetLastID records it.
func (s FileStore) SetLastID(id string) error {
	return writeAtomic(filepath.Join(s.Dir, lastName), []byte(id), 0o600)
}

// Save publishes a result (0644: nmbd reads it).
func (s FileStore) Save(r Result) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return writeAtomic(ResultFile(s.Dir, r.Action), b, 0o644)
}

// ResultFile is the result of one action; action must be a known one.
func ResultFile(dir, action string) string { return filepath.Join(dir, "result-"+action+".json") }

// ReadResult reads a published result (nmbd's side).
func ReadResult(dir, action string) (Result, error) {
	switch action {
	case ActReboot, ActRestart, ActTasks, ActJournal, ActUpdates, ActOoklaInstall, ActOoklaWithdraw:
	default:
		return Result{}, ErrWant
	}
	b, err := readBounded(ResultFile(dir, action), outMax)
	if err != nil {
		return Result{}, err
	}
	var r Result
	if err := json.Unmarshal(b, &r); err != nil {
		return Result{}, err
	}
	return r, nil
}

func writeAtomic(p string, b []byte, mode os.FileMode) error {
	tmp := p + ".tmp"
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, mode) // #nosec G304 -- the helper's own folder
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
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
