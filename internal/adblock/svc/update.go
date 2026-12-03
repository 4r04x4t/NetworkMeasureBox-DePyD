//go:build !router

package svc

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"slices"
	"time"

	"nmb/internal/adblock/lists"
)

// The list schedule (brief N-12 4.6): weekly on Sunday 03:00 in the box's zone with a random
// delay up to 30 minutes, at most one scheduled fetch per list per day; a person-started update
// is held back only by a list's refusal pause and by one update at a time.

const (
	spread   = 30 * time.Minute
	oncePer  = 20 * time.Hour
	checkAll = 10 * time.Minute
)

// Update asks for an update now; false when one runs (busy).
func (s *Service) Update() bool {
	s.mu.Lock()
	busy := s.busy
	s.mu.Unlock()
	if busy {
		return false
	}
	select {
	case s.update <- struct{}{}:
	default:
	}
	return true
}

func (s *Service) updater(ctx context.Context) {
	t := s.Clock.NewTicker(checkAll)
	defer t.Stop()
	next := s.nextRun(s.Clock.Wall())
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.update:
			s.runUpdate(ctx, false)
		case <-t.C():
			if now := s.Clock.Wall(); !now.Before(next) || s.missing() {
				s.runUpdate(ctx, true)
				next = s.nextRun(now)
			}
		}
	}
}

// nextRun is the next Sunday 03:00 local plus the random delay.
func (s *Service) nextRun(now time.Time) time.Time {
	loc := s.zone()
	l := now.In(loc)
	d := time.Date(l.Year(), l.Month(), l.Day(), 3, 0, 0, 0, loc)
	for d.Weekday() != time.Sunday || !d.After(l) {
		d = d.AddDate(0, 0, 1)
	}
	var b [8]byte
	_, _ = rand.Read(b[:])
	return d.Add(time.Duration(binary.BigEndian.Uint64(b[:]) % uint64(spread)))
}

// missing: an enabled list has never been fetched (it is fetched at once, once per day).
func (s *Service) missing() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.ContainsFunc(s.st.Lists, func(l ListState) bool { return l.LastOK == 0 })
}

func (s *Service) runUpdate(ctx context.Context, scheduled bool) {
	s.mu.Lock()
	if s.busy || s.Fetcher == nil {
		s.mu.Unlock()
		return
	}
	s.busy = true
	ids := make([]string, 0, len(s.st.Lists))
	for _, l := range s.st.Lists {
		ids = append(ids, l.ID)
	}
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.busy = false; s.mu.Unlock() }()
	for _, id := range ids {
		s.fetchOne(ctx, id, scheduled)
	}
	s.rebuild()
	s.saveDay()
}

// fetchOne downloads one list; a failure keeps its previous names (N12-R8).
func (s *Service) fetchOne(ctx context.Context, id string, scheduled bool) {
	p, ok := lists.PresetByID(id)
	l, found := s.list(id)
	now := s.Clock.Wall()
	if !ok || !found || now.Before(time.Unix(l.RefusedUntil, 0)) || (scheduled && l.LastTry > 0 && now.Sub(time.Unix(l.LastTry, 0)) < oncePer) {
		return
	}
	l.LastTry = now.Unix()
	r := s.Fetcher.Fetch(ctx, p.URL, l.ETag, l.LastModified)
	l.Result = r.Code
	switch r.Code {
	case lists.CodeOK:
		var names []string
		_ = lists.Parse(r.Body, func(n string) bool { names = append(names, n); return len(names) < lists.MaxNames })
		if err := s.Store.SaveNames(id, names); err != nil {
			l.Result = lists.CodeFailed
			break
		}
		l.ETag, l.LastModified, l.LastOK, l.Names = r.ETag, r.LastModified, now.Unix(), len(names)
	case lists.CodeUnchanged:
		l.LastOK = now.Unix()
	case lists.CodeRefused:
		l.RefusedUntil = r.RetryAfter.Unix()
		s.log("adblock_list_refused")
	}
	s.setList(l)
}

func (s *Service) list(id string) (ListState, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, l := range s.st.Lists {
		if l.ID == id {
			return l, true
		}
	}
	return ListState{}, false
}

func (s *Service) setList(l ListState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.st.Lists {
		if s.st.Lists[i].ID == l.ID {
			s.st.Lists[i] = l
		}
	}
}
