//go:build !router

package store

import (
	"context"
	"sync"

	"nmb/internal/addons"
	"nmb/internal/addons/format"
)

// The shipped theme files (package ADDONS-FIX): listed as "available extensions" with the
// checker's verdict, and offered to a session like an upload (MakeOffer: the same signature
// rule, the same checker, the same install with the "I trust this file" tick when unsigned).

// Available is one shipped theme file the checker accepted.
type Available struct {
	Name   string // the file's name below <lib>/addons/theme
	Theme  format.Theme
	Signed bool
	// Installed is the version of the same id installed now ("" none).
	Installed string
}

// shippedCache holds the checked shipped files: they change only with an update, which
// restarts the daemon. A checker that cannot run leaves the cache empty for the next call.
type shippedCache struct {
	mu     sync.Mutex
	loaded bool
	files  []addons.Shipped
	themes []format.Theme
}

// loadShipped reads and checks the shipped files once; refused files are left out.
func (s *Store) loadShipped(ctx context.Context) error {
	c := &s.sh
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.loaded || s.d.Shipped == nil {
		return nil
	}
	files, err := s.d.Shipped()
	if err != nil {
		return ErrStore
	}
	var keep []addons.Shipped
	var themes []format.Theme
	for _, f := range files {
		r, err := s.d.Checker.Check(ctx, format.KindTheme, f.Bytes)
		if err != nil {
			return ErrCheckFailed
		}
		if r.Accepted() {
			keep, themes = append(keep, f), append(themes, r.Theme)
		}
	}
	c.files, c.themes, c.loaded = keep, themes, true
	return nil
}

// Shipped lists the accepted shipped theme files.
func (s *Store) Shipped(ctx context.Context) ([]Available, error) {
	if err := s.loadShipped(ctx); err != nil {
		return nil, err
	}
	s.sh.mu.Lock()
	out := make([]Available, 0, len(s.sh.files))
	for i, f := range s.sh.files {
		out = append(out, Available{Name: f.Name, Theme: s.sh.themes[i], Signed: len(f.Sig) > 0})
	}
	s.sh.mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.load(ctx) == nil {
		for i := range out {
			if j, ok := s.find(out[i].Theme.ID); ok {
				out[i].Installed = s.list[j].Theme.Version
			}
		}
	}
	return out, nil
}

// OfferShipped makes an offer of the session from a shipped file, as MakeOffer does for an
// upload (its bytes and signature are checked again there).
func (s *Store) OfferShipped(ctx context.Context, session, name string) (Offer, error) {
	if err := s.loadShipped(ctx); err != nil {
		return Offer{}, err
	}
	s.sh.mu.Lock()
	var file, sig []byte
	found := false
	for _, f := range s.sh.files {
		if f.Name == name {
			file, sig, found = f.Bytes, f.Sig, true
		}
	}
	s.sh.mu.Unlock()
	if !found {
		return Offer{}, ErrNotFound
	}
	return s.MakeOffer(ctx, session, file, sig)
}
