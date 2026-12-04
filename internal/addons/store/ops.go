//go:build !router

package store

import (
	"context"
	"encoding/hex"
	"sort"

	"nmb/internal/addons/format"
)

// expire drops offers older than OfferLife. mu is held.
func (s *Store) expire() {
	now := s.d.Clock.Mono()
	for h, o := range s.offers {
		if now.Sub(o.made) >= OfferLife || now.Sub(o.made) < 0 {
			delete(s.offers, h)
		}
	}
}

// Refused is a file the checker refused: its codes and offsets only.
type Refused struct{ Issues []format.Issue }

func (r *Refused) Error() string { return "addon refused" }

// MakeOffer checks an uploaded file (and its detached signature, if sent) and keeps it as an
// offer of the session; nothing is stored. The signature is checked first, as pure crypto over
// the bytes; a signed file must be in its canonical form so that the stored file keeps it.
func (s *Store) MakeOffer(ctx context.Context, session string, file, sig []byte) (Offer, error) {
	if session == "" {
		return Offer{}, ErrNotAllowed
	}
	signed := len(sig) > 0
	switch {
	case signed && len(s.d.Keys) == 0:
		return Offer{}, ErrNoKey
	case signed && !format.VerifySignature(s.d.Keys, format.KindTheme, file, sig):
		return Offer{}, ErrBadSignature
	}
	r, err := s.d.Checker.Check(ctx, format.KindTheme, file)
	if err != nil {
		return Offer{}, ErrCheckFailed
	}
	if !r.Accepted() {
		return Offer{}, &Refused{Issues: r.Issues}
	}
	canon := format.Canonical(&r.Theme)
	if signed && string(canon) != string(file) {
		return Offer{}, ErrSigCanonical
	}
	h := make([]byte, handleBytes)
	if s.d.Rand(h) != nil {
		return Offer{}, ErrStore
	}
	handle := hex.EncodeToString(h)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expire()
	if !s.roomFor(session) {
		return Offer{}, ErrLimit
	}
	s.offers[handle] = &offer{session: session, theme: r.Theme, file: canon, sig: sig, signed: signed, made: s.d.Clock.Mono()}
	of := Offer{Handle: handle, Theme: r.Theme, Signed: signed}
	if i, ok := s.find(r.Theme.ID); ok {
		of.Installed = s.list[i].Theme.Version
	}
	return of, nil
}

// roomFor drops the session's oldest offer when it has MaxOffers; false when MaxSessions other
// sessions hold offers. mu is held.
func (s *Store) roomFor(session string) bool {
	var mine []string
	sessions := map[string]bool{}
	for h, o := range s.offers {
		sessions[o.session] = true
		if o.session == session {
			mine = append(mine, h)
		}
	}
	if !sessions[session] && len(sessions) >= MaxSessions {
		return false
	}
	if len(mine) >= MaxOffers {
		sort.Slice(mine, func(a, b int) bool { return s.offers[mine[a]].made.Before(s.offers[mine[b]].made) })
		delete(s.offers, mine[0])
	}
	return true
}

// Install stores an offer of the session: exactly the checked bytes. An unsigned offer needs
// trust (the second tick). An installed id needs replace. An install never chooses: if the id
// is the chosen one, the choice goes back to the built-in look (unchosen true).
func (s *Store) Install(ctx context.Context, session, handle string, trust, replace bool) (id string, unchosen bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.load(ctx); err != nil {
		return "", false, err
	}
	s.expire()
	o, ok := s.offers[handle]
	if !ok || o.session != session || session == "" {
		return "", false, ErrNotFound
	}
	if !o.signed && !trust {
		return "", false, ErrNeedsTrust
	}
	list, files, sigs := append([]Entry(nil), s.list...), copyMap(s.files), copyMap(s.sigs)
	e := Entry{Theme: o.theme, Signed: o.signed, State: "ok"}
	i, exists := s.find(o.theme.ID)
	switch {
	case exists && !replace:
		return "", false, ErrExists
	case exists:
		list[i] = e
	case len(list)+len(s.kept) >= MaxInstalled:
		return "", false, ErrLimit
	default:
		list = append(list, e)
	}
	files[e.Theme.ID] = o.file
	delete(sigs, e.Theme.ID)
	if o.signed {
		sigs[e.Theme.ID] = o.sig
	}
	active := s.active
	if active == e.Theme.ID {
		active, unchosen = BuiltIn, true
	}
	if err := s.save(active, list, files, sigs); err != nil {
		return "", false, err
	}
	delete(s.offers, handle)
	return e.Theme.ID, unchosen, nil
}

// Select chooses the built-in look or an installed theme in state ok.
func (s *Store) Select(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.load(ctx); err != nil {
		return err
	}
	if _, pkg := s.builtIn(id); id != BuiltIn && !pkg {
		i, ok := s.find(id)
		if !ok || s.list[i].State != "ok" {
			return ErrNotAllowed
		}
	}
	return s.save(id, s.list, s.files, s.sigs)
}

// Remove deletes an installed theme; the one in use is unchosen in the same save.
func (s *Store) Remove(ctx context.Context, id string) (unchosen bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.load(ctx); err != nil {
		return false, err
	}
	i, ok := s.find(id)
	if !ok {
		return false, ErrNotFound
	}
	list := append(append([]Entry(nil), s.list[:i]...), s.list[i+1:]...)
	files, sigs := copyMap(s.files), copyMap(s.sigs)
	delete(files, id)
	delete(sigs, id)
	active := s.active
	if active == id {
		active, unchosen = BuiltIn, true
	}
	return unchosen, s.save(active, list, files, sigs)
}

// DropSession forgets a session's offers (logout).
func (s *Store) DropSession(session string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for h, o := range s.offers {
		if o.session == session {
			delete(s.offers, h)
		}
	}
}

// RemoveBroken deletes the stored files the checker refused.
func (s *Store) RemoveBroken(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.load(ctx); err != nil {
		return err
	}
	kept := s.kept
	s.kept = nil
	if err := s.save(s.active, s.list, s.files, s.sigs); err != nil {
		s.kept = kept
		return err
	}
	return nil
}

// OfferTheme is the checked theme of one of this session's offers (P-09t preview): ok false for
// an unknown, expired or other session's handle.
func (s *Store) OfferTheme(session, handle string) (format.Theme, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expire()
	o, ok := s.offers[handle]
	if !ok || o.session != session {
		return format.Theme{}, false
	}
	return o.theme, true
}
