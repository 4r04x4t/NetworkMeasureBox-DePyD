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
	"sync"
	"time"
)

// Status is update_status.json: the last step and its outcome, shown by the web page and the CLI.
type Status struct {
	State     string `json:"state"` // idle checked uptodate staged applying done rolled_back failed
	Version   string `json:"version,omitempty"`
	Commit    string `json:"commit,omitempty"`
	Installed string `json:"installed,omitempty"`
	Error     string `json:"error,omitempty"`
	TS        int64  `json:"ts"`
}

// States.
const (
	StateIdle       = "idle"
	StateAvailable  = "available"
	StateUpToDate   = "uptodate"
	StateStaged     = "staged"
	StateDone       = "done"
	StateRolledBack = "rolled_back"
	StateFailed     = "failed"
)

// Stager is nmbd's side: it fetches and checks a release into its own staging folder, only when
// the owner asks (Check, Stage), and never writes outside that folder.
type Stager struct {
	Dir       string // nmbd's state folder's update/ (created 0700)
	Keys      []ed25519.PublicKey
	Get       Getter
	Base      string // ReleaseBase
	Arch      string
	Installed Installed
	Now       func() time.Time // the wall clock (internal/clock)

	mu sync.Mutex // one owner action at a time
}

// Offered is a check's answer.
type Offered struct {
	Available bool     `json:"available"`
	Version   string   `json:"version,omitempty"`
	Commit    string   `json:"commit,omitempty"`
	Installed string   `json:"installed"`
	Manifest  Manifest `json:"-"`
	File      File     `json:"-"`
	manifest  []byte
	sig       []byte
}

// Check fetches and verifies the manifest and says whether it offers a newer release.
func (s *Stager) Check(ctx context.Context) (Offered, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, err := s.check(ctx)
	s.record(o, err, "")
	return o, err
}

func (s *Stager) check(ctx context.Context) (Offered, error) {
	o := Offered{Installed: s.Installed.Commit}
	if len(s.Keys) == 0 {
		return o, ErrNoKey // nothing is fetched without a key to check it with
	}
	var mb, sb bytes.Buffer
	if err := s.Get.Get(ctx, s.Base+ManifestName, MaxManifest, &mb); err != nil {
		return o, err
	}
	if err := s.Get.Get(ctx, s.Base+SigName, SigSize, &sb); err != nil {
		return o, err
	}
	m, err := Verify(mb.Bytes(), sb.Bytes(), s.Keys)
	if err != nil {
		return o, err
	}
	o.Version, o.Commit, o.Manifest = m.Version, m.Commit, m
	f, err := Offer(m, s.Installed, s.Arch)
	if errors.Is(err, ErrNotNewer) {
		return o, nil
	}
	if err != nil {
		return o, err
	}
	o.Available, o.File, o.manifest, o.sig = true, f, mb.Bytes(), sb.Bytes()
	return o, nil
}

// Stage checks again, fetches the binary, checks its size and SHA-256, and writes the manifest,
// the signature, nmbd.new and last "ready" (the root helper's trigger) into the folder.
func (s *Stager) Stage(ctx context.Context) (Offered, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, err := s.check(ctx)
	if err == nil && !o.Available {
		err = ErrNotNewer
	}
	if err == nil {
		err = s.stage(ctx, o)
	}
	state := StateStaged
	s.record(o, err, state)
	return o, err
}

func (s *Stager) stage(ctx context.Context, o Offered) error {
	root, err := s.open()
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	for _, n := range []string{ReadyName, BinaryName, ManifestName, SigName} {
		if err := root.Remove(n); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("staging folder: %w", err)
		}
	}
	bf, err := root.OpenFile(BinaryName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("staging folder: %w", err)
	}
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(s.Get.Get(ctx, s.Base+o.File.Name, o.File.Size, pw)) }()
	err = Copy(bf, pr, o.File)
	_ = pr.Close()
	if err == nil {
		err = bf.Sync()
	}
	if cerr := bf.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = root.Remove(BinaryName)
		return err
	}
	if err := writeFile(root, ManifestName, o.manifest); err != nil {
		return err
	}
	if err := writeFile(root, SigName, o.sig); err != nil {
		return err
	}
	return writeFile(root, ReadyName, []byte(o.Commit+" "+o.File.SHA256+"\n"))
}

// open opens the folder as a root no path can leave. The install makes it (nmbd's seccomp filter
// refuses mkdir: packaging/README.md); a test bed's Mkdir here only helps where it is allowed.
func (s *Stager) open() (*os.Root, error) {
	_ = os.Mkdir(s.Dir, 0o700)
	fi, err := os.Lstat(s.Dir)
	if err != nil || !fi.IsDir() || fi.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("staging folder: not a private folder")
	}
	return os.OpenRoot(s.Dir)
}

// writeFile writes name through a temporary file and a rename.
func writeFile(root *os.Root, name string, b []byte) error {
	tmp := name + ".tmp"
	_ = root.Remove(tmp)
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("staging folder: %w", err)
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = root.Rename(tmp, name)
	}
	if err != nil {
		_ = root.Remove(tmp)
		return fmt.Errorf("staging folder: %w", err)
	}
	return nil
}

// record writes the status file (best effort: the answer carries the same).
func (s *Stager) record(o Offered, err error, staged string) {
	st := Status{State: StateUpToDate, Version: o.Version, Commit: o.Commit, Installed: s.Installed.Commit, TS: s.now().UnixMilli()}
	switch {
	case err != nil:
		st.State, st.Error = StateFailed, err.Error()
	case staged != "":
		st.State = staged
	case o.Available:
		st.State = StateAvailable
	}
	b, _ := json.Marshal(st)
	if root, oerr := s.open(); oerr == nil {
		_ = writeFile(root, StatusName, b)
		_ = root.Close()
	}
}

func (s *Stager) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Time{}
}

// ReadStatus reads the status file of dir (idle when there is none or it is not readable).
func ReadStatus(dir string) Status {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Status{State: StateIdle}
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(StatusName)
	if err != nil {
		return Status{State: StateIdle}
	}
	defer func() { _ = f.Close() }()
	var st Status
	if json.NewDecoder(io.LimitReader(f, 4096)).Decode(&st) != nil || !wordRE.MatchString(st.State) {
		return Status{State: StateIdle}
	}
	return st
}

// refusals are the errors of a check the box turned down before it fetched anything that could
// fail: a refusal is not a fault of the update path.
var refusals = map[string]bool{ErrNoKey.Error(): true, ErrUnknown.Error(): true, ErrNoArch.Error(): true}

// Service is the update path's own state for a service list: available, staged and applying
// while a release is offered, waits or installs; idle otherwise. The last attempt's outcome is Last, kept apart.
func (st Status) Service() string {
	if st.State == StateStaged || st.State == StateAvailable || st.State == "applying" {
		return st.State
	}
	return StateIdle
}

// Last says how the last attempt ended when it did not end well ("" otherwise), e.g.
// "last attempt refused: no release key, 2026-12-05 15:05 UTC".
func (st Status) Last() string {
	var word string
	switch {
	case st.State == StateRolledBack:
		word = "rolled back"
	case st.State != StateFailed:
		return ""
	case refusals[st.Error]:
		word = "refused"
	default:
		word = "failed"
	}
	s := "last attempt " + word
	if e := oneLine(st.Error); e != "" {
		s += ": " + e
	}
	if st.TS > 0 {
		s += ", " + time.UnixMilli(st.TS).UTC().Format("2006-01-02 15:04 UTC")
	}
	return s
}

// Summary is Service with Last in brackets, e.g. "idle (last attempt refused: no release key, …)".
func (st Status) Summary() string {
	if l := st.Last(); l != "" {
		return st.Service() + " (" + l + ")"
	}
	return st.Service()
}

// oneLine keeps a file's error text short and printable.
func oneLine(s string) string {
	b := []rune(s)
	if len(b) > 120 {
		b = b[:120]
	}
	for i, r := range b {
		if r < 0x20 || r == 0x7f {
			b[i] = ' '
		}
	}
	return string(b)
}
