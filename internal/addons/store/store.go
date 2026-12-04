//go:build !router

// Package store keeps the installed theme add-ons, the choice and the offers (brief P-09 5.4,
// 5.5; addendum P-09s 3-5). The web component never parses an add-on file: every file goes
// through the Checker, and what is stored and served is written by this package from the
// checked values (format.Canonical). One state file holds the canonical files, their
// signatures and the choice; it is written whole (atomic rename) by the caller's Files.
package store

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"nmb/internal/addons/format"
	"nmb/internal/clock"
)

// Limits (P-09 5.4).
const (
	MaxInstalled     = 16
	MaxOffers        = 4
	MaxSessions      = 8
	OfferLife        = 15 * time.Minute
	stateVersion     = 1
	BuiltIn          = "amoled"
	handleBytes      = 16
	MaxStateFileSize = MaxInstalled*(2*format.PackageLimit+2*format.SigSize+64) + 256
)

// Refusal codes the API names.
var (
	ErrNotFound      = errors.New("not_found")
	ErrExists        = errors.New("addon_exists")
	ErrLimit         = errors.New("addon_limit")
	ErrNotAllowed    = errors.New("not_allowed")
	ErrNeedsTrust    = errors.New("unsigned_needs_trust")
	ErrBadSignature  = errors.New("signature_invalid")
	ErrNoKey         = errors.New("no_addon_key")
	ErrSigCanonical  = errors.New("signed_not_canonical")
	ErrStore         = errors.New("store_failed")
	ErrStoreTooLarge = errors.New("store_too_large")
)

// Files reads and writes the one state file (nil, nil when it does not exist).
type Files interface {
	Read() ([]byte, error)
	Write([]byte) error
}

// Deps are the store's parts.
type Deps struct {
	Files   Files
	Checker Checker
	Clock   clock.Clock
	// Keys are the add-on public keys built into this build (never the update key).
	Keys []ed25519.PublicKey
	// BuiltIns are the box's own theme packages (package P-09t): listed, choosable, never
	// removed or stored.
	BuiltIns []format.Theme
	// Rand is the kernel's random source (crypto/rand.Reader when nil).
	Rand func([]byte) error
}

// Entry is one installed theme as listed.
type Entry struct {
	Theme  format.Theme
	Signed bool
	// State: ok, broken (the checker refused the stored file, it is not its canonical form,
	// or its signature does not hold) or unchecked (the checker could not run).
	State string
}

type offer struct {
	session string
	theme   format.Theme
	file    []byte
	sig     []byte
	signed  bool
	made    clock.Mono
}

// Offer is an offer as listed.
type Offer struct {
	Handle string
	Theme  format.Theme
	Signed bool
	// Installed is the version of the same id already installed ("" none).
	Installed string
}

// Store is the theme store.
type Store struct {
	d      Deps
	mu     sync.Mutex
	loaded bool
	list   []Entry
	sigs   map[string][]byte
	files  map[string][]byte
	active string
	offers map[string]*offer
	// kept are stored files the checker refused: listed as broken, never deleted by a save.
	kept []storedFile
}

// New makes the store; the state file is read and every file re-checked at the first use.
func New(d Deps) (*Store, error) {
	if d.Files == nil || d.Checker == nil || d.Clock == nil {
		return nil, errors.New("addon store: files, checker and clock are needed")
	}
	if d.Rand == nil {
		d.Rand = func(b []byte) error { _, err := rand.Read(b); return err }
	}
	return &Store{d: d, offers: map[string]*offer{}}, nil
}

// stored is the state file's form (written by this package only).
type stored struct {
	Version int          `json:"version"`
	Active  string       `json:"active"`
	Themes  []storedFile `json:"themes"`
}

type storedFile struct {
	File string `json:"file"`
	Sig  string `json:"sig,omitempty"`
}

// load reads the state file and re-checks every stored file through the checker. mu is held.
func (s *Store) load(ctx context.Context) error {
	if s.loaded {
		return nil
	}
	raw, err := s.d.Files.Read()
	if err != nil {
		return ErrStore
	}
	var st stored
	if len(raw) > 0 {
		if len(raw) > MaxStateFileSize || json.Unmarshal(raw, &st) != nil || st.Version != stateVersion || len(st.Themes) > 2*MaxInstalled {
			return ErrStore
		}
	}
	s.list, s.sigs, s.files, s.kept = nil, map[string][]byte{}, map[string][]byte{}, nil
	for _, f := range st.Themes {
		if err := s.recheck(ctx, f); err != nil {
			return err // the checker cannot run: nothing is usable, the next call tries again
		}
	}
	s.active = st.Active
	s.loaded = true
	return nil
}

// recheck adds one stored file: ok only when the checker accepts it, the parent's canonical
// bytes equal it and a signature, if any, holds.
func (s *Store) recheck(ctx context.Context, f storedFile) error {
	file := []byte(f.File)
	r, err := s.d.Checker.Check(ctx, format.KindTheme, file)
	if err != nil {
		return ErrCheckFailed
	}
	if _, dup := s.files[r.Theme.ID]; !r.Accepted() || dup {
		s.kept = append(s.kept, f)
		return nil
	}
	e := Entry{Theme: r.Theme, State: "ok"}
	if string(format.Canonical(&r.Theme)) != f.File {
		e.State = "broken"
	}
	if f.Sig != "" {
		sig, herr := hex.DecodeString(f.Sig)
		e.Signed = herr == nil && format.VerifySignature(s.d.Keys, format.KindTheme, file, sig)
		if !e.Signed {
			e.State = "broken"
		}
		s.sigs[e.Theme.ID] = sig
	}
	s.files[e.Theme.ID] = file
	s.list = append(s.list, e)
	return nil
}

// Broken is the number of stored files the checker refused (they carry no id that could be
// shown).
func (s *Store) Broken() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.kept)
}

// save writes the state file from the kept canonical files. mu is held.
func (s *Store) save(active string, list []Entry, files, sigs map[string][]byte) error {
	st := stored{Version: stateVersion, Active: active, Themes: []storedFile{}}
	for _, e := range list {
		f := storedFile{File: string(files[e.Theme.ID])}
		if sig := sigs[e.Theme.ID]; len(sig) > 0 {
			f.Sig = hex.EncodeToString(sig)
		}
		st.Themes = append(st.Themes, f)
	}
	st.Themes = append(st.Themes, s.kept...)
	b, err := json.Marshal(st)
	if err != nil || len(b) > MaxStateFileSize {
		return ErrStoreTooLarge
	}
	if s.d.Files.Write(b) != nil {
		return ErrStore
	}
	s.active, s.list, s.files, s.sigs = active, list, files, sigs
	return nil
}

func (s *Store) find(id string) (int, bool) {
	for i, e := range s.list {
		if e.Theme.ID == id {
			return i, true
		}
	}
	return -1, false
}

// List is the installed themes, the choice and this session's offers.
func (s *Store) List(ctx context.Context, session string) ([]Entry, string, []Offer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.load(ctx); err != nil {
		return nil, "", nil, err
	}
	s.expire()
	var offers []Offer
	for h, o := range s.offers {
		if o.session != session {
			continue
		}
		of := Offer{Handle: h, Theme: o.theme, Signed: o.signed}
		if i, ok := s.find(o.theme.ID); ok {
			of.Installed = s.list[i].Theme.Version
		}
		offers = append(offers, of)
	}
	out := make([]Entry, 0, len(s.d.BuiltIns)+len(s.list))
	for _, t := range s.d.BuiltIns {
		out = append(out, Entry{Theme: t, State: "builtin"})
	}
	return append(out, s.list...), s.effective(), offers, nil
}

// builtIn is the built-in package of id.
func (s *Store) builtIn(id string) (format.Theme, bool) {
	for _, t := range s.d.BuiltIns {
		if t.ID == id {
			return t, true
		}
	}
	return format.Theme{}, false
}

// effective is the active id when it is a built-in package or installed and ok, else the
// built-in look.
func (s *Store) effective() string {
	if _, ok := s.builtIn(s.active); ok {
		return s.active
	}
	if i, ok := s.find(s.active); ok && s.list[i].State == "ok" {
		return s.active
	}
	return BuiltIn
}

// Active is the theme to serve: ok false for the built-in look.
func (s *Store) Active(ctx context.Context) (format.Theme, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.load(ctx) != nil {
		return format.Theme{}, false
	}
	id := s.effective()
	if id == BuiltIn {
		return format.Theme{}, false
	}
	if t, ok := s.builtIn(id); ok {
		return t, true
	}
	i, _ := s.find(id)
	return s.list[i].Theme, true
}

func copyMap(m map[string][]byte) map[string][]byte {
	out := make(map[string][]byte, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
