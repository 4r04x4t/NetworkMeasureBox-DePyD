//go:build !router

package update

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// HealthWait is how long the new nmbd has to report healthy (owner decision D3, 2026-12-04).
const HealthWait = 90 * time.Second

// Applier is the root helper's work (cmd/nmb-update-apply), started by nmb-update.path when
// nmbd's staging folder holds "ready". It trusts nothing nmbd checked: it verifies the signature
// and the SHA-256 again from the staged files, runs the new binary's self-test unprivileged,
// keeps the running binary as <bin>.previous, renames the new one over <bin> (atomic), restarts
// nmbd and waits for health; without health within Wait it puts the previous binary back.
type Applier struct {
	StageDir  string // nmbd's staging folder (read; only ready and the status are changed)
	Bin       string // the installed binary, e.g. /usr/bin/nmbd
	Keys      []ed25519.PublicKey
	Arch      string
	Installed Installed
	SelfTest  func(ctx context.Context, path, commit string) error // unprivileged run of the new binary
	Restart   func(ctx context.Context) error
	Healthy   func(ctx context.Context, commit string) bool
	Sleep     func(ctx context.Context, d time.Duration) error
	Now       func() time.Time
	Wait      time.Duration // HealthWait
	Poll      time.Duration // time between two health questions
	Log       io.Writer     // one line per step (the journal)
}

// Apply runs one update. The staged files are consumed (ready removed) whatever the outcome.
func (a *Applier) Apply(ctx context.Context) error {
	m, f, data, err := a.load()
	a.consume()
	if err != nil {
		a.finish(Status{State: StateFailed, Error: err.Error(), Installed: a.Installed.Commit})
		return err
	}
	st := Status{Version: m.Version, Commit: m.Commit, Installed: a.Installed.Commit}
	a.logf("verified release %s (%s), %d bytes", m.Version, m.Commit, f.Size)
	err = a.swap(ctx, m, data)
	switch {
	case err == nil:
		st.State = StateDone
		a.logf("release %s healthy", m.Version)
	case errors.Is(err, errRolledBack):
		st.State, st.Error = StateRolledBack, err.Error()
	default:
		st.State, st.Error = StateFailed, err.Error()
	}
	a.finish(st)
	return err
}

var errRolledBack = errors.New("the new nmbd did not report healthy: previous version restored")

// load reads and checks everything from the staging folder: no symlink, regular files owned
// by the folder's owner, bounded sizes, the signature, the newer release, ready naming the
// same commit and SHA-256, and the binary's size and SHA-256.
func (a *Applier) load() (Manifest, File, []byte, error) {
	if len(a.Keys) == 0 {
		return Manifest{}, File{}, nil, ErrNoKey
	}
	dir, err := os.Lstat(a.StageDir)
	if err != nil || !dir.IsDir() || dir.Mode().Perm()&0o077 != 0 {
		return Manifest{}, File{}, nil, errors.New("staging folder: not a private folder")
	}
	root, err := os.OpenRoot(a.StageDir)
	if err != nil {
		return Manifest{}, File{}, nil, err
	}
	defer func() { _ = root.Close() }()
	read := func(name string, max int64) ([]byte, error) { return readStaged(root, dir, name, max) }
	mb, err := read(ManifestName, MaxManifest)
	if err != nil {
		return Manifest{}, File{}, nil, err
	}
	sb, err := read(SigName, SigSize)
	if err != nil {
		return Manifest{}, File{}, nil, err
	}
	m, err := Verify(mb, sb, a.Keys)
	if err != nil {
		return Manifest{}, File{}, nil, err
	}
	f, err := Offer(m, a.Installed, a.Arch)
	if err != nil {
		return Manifest{}, File{}, nil, err
	}
	rb, err := read(ReadyName, 128)
	if err != nil {
		return Manifest{}, File{}, nil, err
	}
	if strings.TrimSpace(string(rb)) != m.Commit+" "+f.SHA256 {
		return Manifest{}, File{}, nil, errors.New("staged ready does not name the signed release")
	}
	bb, err := read(BinaryName, MaxBinary)
	if err != nil {
		return Manifest{}, File{}, nil, err
	}
	if err := Copy(io.Discard, bytes.NewReader(bb), f); err != nil {
		return Manifest{}, File{}, nil, err
	}
	return m, f, bb, nil
}

// readStaged reads name from the staging root: a regular file of dir's owner, at most max bytes
// (one more is read, so a longer file fails the checks after).
func readStaged(root *os.Root, dir os.FileInfo, name string, max int64) ([]byte, error) {
	fi, err := root.Lstat(name)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > max || !sameOwner(fi, dir) {
		return nil, fmt.Errorf("staged %s: not a plain file of the folder's owner", name)
	}
	fl, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = fl.Close() }()
	return io.ReadAll(io.LimitReader(fl, max+1))
}

// swap installs data as Bin, keeping the running binary as Bin.previous, and rolls back when
// the new nmbd is not healthy within Wait.
func (a *Applier) swap(ctx context.Context, m Manifest, data []byte) error {
	newPath, prev := a.Bin+".new", a.Bin+".previous"
	if err := writeExec(newPath, data); err != nil {
		return err
	}
	if err := a.SelfTest(ctx, newPath, m.Commit); err != nil {
		_ = os.Remove(newPath)
		return fmt.Errorf("self-test of the new binary: %w", err)
	}
	old, err := os.ReadFile(a.Bin)
	if err != nil {
		_ = os.Remove(newPath)
		return fmt.Errorf("reading the installed binary: %w", err)
	}
	if err := writeExec(prev+".tmp", old); err != nil {
		_ = os.Remove(newPath)
		return err
	}
	if err := os.Rename(prev+".tmp", prev); err != nil {
		_ = os.Remove(newPath)
		return err
	}
	if err := os.Rename(newPath, a.Bin); err != nil {
		_ = os.Remove(newPath)
		return err
	}
	syncDir(filepath.Dir(a.Bin))
	a.logf("installed %s; previous kept as %s; restarting", m.Version, prev)
	if err := a.Restart(ctx); err == nil && a.waitHealthy(ctx, m.Commit) {
		return nil
	}
	a.logf("no health within %v: rolling back", a.wait())
	if err := writeExec(newPath, old); err != nil {
		return fmt.Errorf("rollback: %w", err)
	}
	if err := os.Rename(newPath, a.Bin); err != nil {
		return fmt.Errorf("rollback: %w", err)
	}
	syncDir(filepath.Dir(a.Bin))
	if err := a.Restart(ctx); err != nil {
		return fmt.Errorf("rollback restart: %w", err)
	}
	return errRolledBack
}

func (a *Applier) wait() time.Duration {
	if a.Wait > 0 {
		return a.Wait
	}
	return HealthWait
}

// healthyInARow is how many health answers in a row count as healthy (a build that dies a few
// seconds after its start must not pass on one early answer).
const healthyInARow = 4

// waitHealthy asks until the new nmbd reports healthy healthyInARow times in a row, or Wait is
// over.
func (a *Applier) waitHealthy(ctx context.Context, commit string) bool {
	poll := a.Poll
	if poll <= 0 {
		poll = 3 * time.Second
	}
	good := 0
	for spent := time.Duration(0); spent <= a.wait(); spent += poll {
		if a.Healthy(ctx, commit) {
			good++
		} else {
			good = 0
		}
		if good >= healthyInARow {
			return true
		}
		if a.Sleep(ctx, poll) != nil {
			return false
		}
	}
	return false
}

// writeExec writes path new (0755, synced), replacing a leftover.
func writeExec(path string, data []byte) error {
	_ = os.Remove(path)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755) // #nosec G302 G304 -- a program file must be executable; the updater's own staging path
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}

func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil { // #nosec G304 -- a folder of the updater's own paths, opened for fsync
		_ = d.Sync()
		_ = d.Close()
	}
}

// consume removes ready, so one staging is applied once.
func (a *Applier) consume() {
	if root, err := os.OpenRoot(a.StageDir); err == nil {
		_ = root.Remove(ReadyName)
		_ = root.Remove(BinaryName)
		_ = root.Close()
	}
}

// finish writes the status file, owned by the folder's owner so nmbd can replace it later.
func (a *Applier) finish(st Status) {
	if a.Now != nil {
		st.TS = a.Now().UnixMilli()
	}
	if st.Error != "" {
		a.logf("update %s: %s", st.State, st.Error)
	}
	b, _ := json.Marshal(st)
	root, err := os.OpenRoot(a.StageDir)
	if err != nil {
		return
	}
	defer func() { _ = root.Close() }()
	if writeFile(root, StatusName, b) == nil {
		if dir, err := os.Lstat(a.StageDir); err == nil {
			chownLike(root, StatusName, dir)
		}
	}
}

func (a *Applier) logf(format string, v ...any) {
	if a.Log != nil {
		_, _ = fmt.Fprintf(a.Log, "nmb-update: "+format+"\n", v...)
	}
}
