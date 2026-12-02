package config

import (
	"context"
	"slices"
	"strings"
	"sync"
)

// Apply restarts, subscribers and the base-snapshot check (brief 3.2 "Publish", 5.5; F-04a
// 3.10.2, O-F04-013; REQ-TS-0206).

// Apply outcomes (honest results: never "done" for a failed restart).
const (
	ApplyDone    = "done"
	ApplyFailed  = "failed"
	applyPrefix  = "restart:"
	codeConflict = "conflict"
	// maxOrigins is how many origins a merged notice names (5.5).
	maxOrigins = 16
)

// ApplyOutcome is the restart result of one component.
type ApplyOutcome struct {
	Component string `json:"component"`
	State     string `json:"state"`
}

// applyRestarts asks the wiring's restart of each component whose apply column names it for a
// changed key (Options.Restart; nil: none, every outcome failed).
func (s *Store) applyRestarts(changed []string) []ApplyOutcome {
	var comps []string
	for _, name := range changed {
		if k, ok := s.opts.Table.Lookup(name); ok && strings.HasPrefix(k.Apply, applyPrefix) {
			if c := strings.TrimPrefix(k.Apply, applyPrefix); !slices.Contains(comps, c) {
				comps = append(comps, c)
			}
		}
	}
	slices.Sort(comps)
	out := make([]ApplyOutcome, 0, len(comps))
	for _, c := range comps {
		state := ApplyDone
		if s.opts.Restart == nil || s.opts.Restart(c) != nil {
			state = ApplyFailed
			s.emit("config_apply_failed", "", []string{c})
		}
		out = append(out, ApplyOutcome{Component: c, State: state})
	}
	s.lastApply = out
	return out
}

// Notice is what a subscriber gets: the newest snapshot id and the union of the keys changed
// since the last delivered notice, with up to maxOrigins origins and the count of the others.
type Notice struct {
	ID      SnapshotID
	Keys    []string
	Origins []string
	More    int
}

// Subscription is one subscriber's pending notice (5.5): it merges while undelivered, so a slow
// subscriber never blocks a writer and never misses a key.
type Subscription struct {
	mu      sync.Mutex
	pending *Notice
	merges  int
	ready   chan struct{}
}

// Subscribe adds a subscriber.
func (s *Store) Subscribe() *Subscription {
	sub := &Subscription{ready: make(chan struct{}, 1)}
	s.subMu.Lock()
	s.subs = append(s.subs, sub)
	s.subMu.Unlock()
	return sub
}

// Ready is signalled when a notice is pending.
func (u *Subscription) Ready() <-chan struct{} { return u.ready }

// Take returns the pending notice (ok false when none) and clears it.
func (u *Subscription) Take() (Notice, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.pending == nil {
		return Notice{}, false
	}
	n := *u.pending
	u.pending = nil
	return n, true
}

// Lagging is how many notices merged into an undelivered one (subscribers_lagging).
func (u *Subscription) Lagging() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.merges
}

func (u *Subscription) add(id SnapshotID, keys []string, origin string) {
	u.mu.Lock()
	if u.pending == nil {
		u.pending = &Notice{}
	} else {
		u.merges++
	}
	n := u.pending
	n.ID = id
	for _, k := range keys {
		if !slices.Contains(n.Keys, k) {
			n.Keys = append(n.Keys, k)
		}
	}
	slices.Sort(n.Keys)
	switch {
	case slices.Contains(n.Origins, origin):
	case len(n.Origins) < maxOrigins:
		n.Origins = append(n.Origins, origin)
	default:
		n.More++
	}
	u.mu.Unlock()
	select {
	case u.ready <- struct{}{}:
	default:
	}
}

// notify gives every subscriber the change.
func (s *Store) notify(id SnapshotID, keys []string, origin string) {
	if len(keys) == 0 {
		return
	}
	s.subMu.Lock()
	subs := slices.Clone(s.subs)
	s.subMu.Unlock()
	for _, u := range subs {
		u.add(id, keys, origin)
	}
}

// UpdateFrom is Update with the snapshot the caller's change set was made from: a base of
// another run of the store is a conflict (F-04a 3.10.2, O-F04-013); keys the set does not name
// are never touched, so an older base of this run is no conflict.
func (w *Writer) UpdateFrom(ctx context.Context, base SnapshotID, changes []Change) (Result, error) {
	if base.Run != w.s.run {
		return Result{}, w.s.refusal(codeConflict, "")
	}
	return w.Update(ctx, changes)
}
