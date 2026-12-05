package rtnl

import (
	"context"
	"errors"
	"maps"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"

	"nmb/platform/linux/nl"
)

// Snapshot is the kernel's network state as the watcher last knew it. It is never changed after
// it is published: readers keep it as long as they like.
type Snapshot struct {
	Links  map[int32]Link
	Addrs  []Addr
	Routes []Route // tables main and 150-159
	Rules  []Rule
	// Resyncs counts full reads after the first (lost events, F04d-R08); Events the events
	// applied.
	Resyncs, Events uint64
}

// UsableAddr is LinkHasUsableAddress (F-04d 4.1.3) on the snapshot: the first usable address
// of the family (4 or 6) on the link.
func (s *Snapshot) UsableAddr(link int32, family int) (netip.Addr, bool) {
	for _, a := range s.Addrs {
		ip := a.Prefix.Addr()
		if a.Link == link && ((family == 4) == ip.Is4()) && a.Usable() {
			return ip, true
		}
	}
	return netip.Addr{}, false
}

// eventGroups are the multicast groups of F-04d 4.1 the watcher listens to.
var eventGroups = []uint32{unix.RTNLGRP_LINK, unix.RTNLGRP_IPV4_IFADDR, unix.RTNLGRP_IPV6_IFADDR,
	unix.RTNLGRP_IPV4_ROUTE, unix.RTNLGRP_IPV6_ROUTE, unix.RTNLGRP_IPV4_RULE, unix.RTNLGRP_IPV6_RULE}

// rcvBuf is the receive buffer asked for (F-04d 4.1.4: 1 MiB).
const rcvBuf = 1 << 20

// waitSlice is how long one receive waits before Run checks its context.
const waitSlice = 250 * time.Millisecond

// Watcher keeps the Snapshot from rtnetlink events (REQ-RM-0021: no polling). One goroutine
// runs Run; any number read Current and wait on their notices.
type Watcher struct {
	b   *Backend
	sub *nl.Sub
	cur atomic.Pointer[Snapshot]

	mu   sync.Mutex
	subs []chan struct{}
}

// NewWatcher subscribes in the namespace of the calling thread (the backend's).
func NewWatcher(b *Backend) (*Watcher, error) {
	sub, err := nl.Subscribe(unix.NETLINK_ROUTE, eventGroups, rcvBuf)
	if err != nil {
		return nil, err
	}
	return &Watcher{b: b, sub: sub}, nil
}

// RcvBuf is the subscription's buffer as the kernel set it.
func (w *Watcher) RcvBuf() int { return w.sub.RcvBuf() }

// Current is the newest snapshot; nil before the first full read.
func (w *Watcher) Current() *Snapshot { return w.cur.Load() }

// Notices returns a channel that receives a value after the snapshot changed; changes coalesce,
// so a slow reader never blocks the watcher. Each call is a new subscription that only sees the
// changes after it: a reader calls it once, before it reads Current, and keeps the channel
// (a call per wait misses a change published in between and leaks one channel per call).
func (w *Watcher) Notices() <-chan struct{} {
	ch := make(chan struct{}, 1)
	w.mu.Lock()
	w.subs = append(w.subs, ch)
	w.mu.Unlock()
	return ch
}

func (w *Watcher) publish(s *Snapshot) {
	w.cur.Store(s)
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, ch := range w.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// Run reads the full state, then applies events until ctx ends; a lost event leads to a full
// read again. It closes the subscription when it returns.
func (w *Watcher) Run(ctx context.Context) error {
	defer func() { _ = w.sub.Close() }()
	if err := w.resync(ctx, 0); err != nil {
		return err
	}
	for ctx.Err() == nil {
		msgs, err := w.sub.Receive(waitSlice)
		switch {
		case errors.Is(err, nl.ErrNoEvent):
			continue
		case errors.Is(err, nl.ErrResync):
			err = w.resync(ctx, w.Current().Resyncs+1)
		case err == nil:
			err = w.apply(ctx, msgs)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (w *Watcher) resync(ctx context.Context, n uint64) error {
	s, err := w.b.Snapshot(ctx)
	if err != nil {
		return err
	}
	s.Resyncs = n
	if old := w.Current(); old != nil {
		s.Events = old.Events
	}
	w.publish(s)
	return nil
}

// Snapshot takes a full snapshot by dumps (the watcher's resync, and readers without one).
func (b *Backend) Snapshot(ctx context.Context) (*Snapshot, error) {
	links, err := b.Links(ctx)
	if err != nil {
		return nil, err
	}
	s := &Snapshot{Links: make(map[int32]Link, len(links))}
	for _, l := range links {
		s.Links[l.Index] = l
	}
	if s.Addrs, err = b.Addrs(ctx, 0); err != nil {
		return nil, err
	}
	if s.Routes, err = b.KeptRoutes(ctx); err != nil {
		return nil, err
	}
	if s.Rules, err = b.Rules(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

// apply builds the next snapshot from one datagram of events. A link that came, went or
// changed its state makes the routes be read again: the kernel removes IPv4 routes of a link
// without telling.
func (w *Watcher) apply(ctx context.Context, msgs []nl.Message) error {
	old := w.Current()
	s := &Snapshot{Links: maps.Clone(old.Links), Addrs: slices.Clone(old.Addrs), Routes: slices.Clone(old.Routes),
		Rules: slices.Clone(old.Rules), Resyncs: old.Resyncs, Events: old.Events}
	reroute := false
	for _, m := range msgs {
		lk, err := s.applyOne(m)
		if err != nil {
			return w.resync(ctx, old.Resyncs+1) // an event that cannot be read is a lost event
		}
		reroute = reroute || lk
		s.Events++
	}
	if reroute {
		rs, err := w.b.KeptRoutes(ctx)
		if err != nil {
			return err
		}
		s.Routes = rs
	}
	w.publish(s)
	return nil
}

func (s *Snapshot) applyOne(m nl.Message) (bool, error) {
	switch m.Type {
	case unix.RTM_NEWLINK, unix.RTM_DELLINK:
		l, err := decodeLink(m.Data)
		if err != nil {
			return false, err
		}
		if m.Type == unix.RTM_DELLINK {
			delete(s.Links, l.Index)
			s.Addrs = slices.DeleteFunc(s.Addrs, func(a Addr) bool { return a.Link == l.Index })
		} else {
			s.Links[l.Index] = l
		}
		return true, nil
	case unix.RTM_NEWADDR, unix.RTM_DELADDR:
		a, err := decodeAddr(m.Data)
		if err == nil {
			s.Addrs = upsert(s.Addrs, a, m.Type == unix.RTM_NEWADDR, func(x Addr) bool { return x.Link == a.Link && x.Prefix == a.Prefix })
		}
		return false, err
	case unix.RTM_NEWROUTE, unix.RTM_DELROUTE:
		r, err := decodeRoute(m.Data)
		if err == nil && kept(r.Table) {
			match := sameRoute(r)
			if m.Type == unix.RTM_NEWROUTE && m.Flags&unix.NLM_F_REPLACE != 0 && r.Family == afInet {
				match = sameKey(r) // an IPv4 replace takes the key's route whatever its path (GAPS-6 item 2)
			}
			s.Routes = upsert(s.Routes, r, m.Type == unix.RTM_NEWROUTE, match)
		}
		return false, err
	case unix.RTM_NEWRULE, unix.RTM_DELRULE:
		r, err := decodeRule(m.Data)
		if err == nil {
			s.Rules = upsert(s.Rules, r, m.Type == unix.RTM_NEWRULE, sameRule(r))
		}
		return false, err
	}
	return false, nil
}

func kept(t uint32) bool { return t == TableMain || (t >= TablePolicyLo && t <= TablePolicyHi) }

func sameRoute(r Route) func(Route) bool {
	return func(x Route) bool {
		return x.Family == r.Family && x.Table == r.Table && x.Dst == r.Dst && x.Metric == r.Metric &&
			x.Type == r.Type && x.Gateway == r.Gateway && x.Link == r.Link
	}
}

// sameKey is IPv4's route key: table, destination, metric and type (no path).
func sameKey(r Route) func(Route) bool {
	return func(x Route) bool {
		return x.Family == r.Family && x.Table == r.Table && x.Dst == r.Dst && x.Metric == r.Metric && x.Type == r.Type
	}
}

func sameRule(r Rule) func(Rule) bool {
	return func(x Rule) bool {
		return x.Family == r.Family && x.Priority == r.Priority && x.Table == r.Table && x.From == r.From &&
			x.To == r.To && x.IIF == r.IIF && x.OIF == r.OIF && x.FwMark == r.FwMark
	}
}

// upsert replaces or appends v (add) or removes it (delete), by the match.
func upsert[T any](list []T, v T, add bool, match func(T) bool) []T {
	list = slices.DeleteFunc(list, match)
	if add {
		list = append(list, v)
	}
	return list
}
