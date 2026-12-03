package dhcpd

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"nmb/internal/clock"
)

// States of the service.
const (
	StateServing = "serving"
	StateForeign = "foreign_server" // another server answered before the box served: not served
	StateUnknown = "probe_failed"   // the probe could not run: not served (the safe side)
	StateFailed  = "socket_failed"
	StateProbing = "probing"
)

// Recheck is how often the link is probed again (brief N-05 4.4.3).
const Recheck = time.Minute

// Status is the service's part of netd's status. Lease addresses and host names are shown to
// the logged-in owner only (the web route is owner-only); a MAC never leaves netd whole.
type Status struct {
	State     string      `json:"state"`
	Leases    int         `json:"leases"`
	Requests  uint64      `json:"requests"`                  // valid messages answered or not
	Foreign   []string    `json:"foreign_servers,omitempty"` // server ids (LAN side)
	Warning   string      `json:"warning,omitempty"`         // a server seen while serving
	List      []LeaseView `json:"lease_list"`                // at most MaxListed, by address
	Truncated bool        `json:"lease_list_truncated"`
}

// MaxListed bounds the leases in the status (netd's status reply is at most 64 KiB).
const MaxListed = 200

// LeaseView is one lease for the owner's page, the MAC masked to its last two bytes.
type LeaseView struct {
	IP      string `json:"ip"`
	Host    string `json:"hostname"`
	MAC     string `json:"mac"`        // "**:**:**:**:ab:cd"
	Expires int64  `json:"expires_ts"` // 0: infinite
}

// views is the masked list, sorted by address, at most MaxListed.
func views(ls []Lease) ([]LeaseView, bool) {
	slices.SortFunc(ls, func(a, b Lease) int { return a.IP.Compare(b.IP) })
	out := make([]LeaseView, 0, min(len(ls), MaxListed))
	for _, l := range ls[:min(len(ls), MaxListed)] {
		v := LeaseView{IP: l.IP.String(), Host: l.Host, MAC: fmt.Sprintf("**:**:**:**:%02x:%02x", l.MAC[4], l.MAC[5])}
		if !l.Expires.IsZero() {
			v.Expires = l.Expires.Unix()
		}
		out = append(out, v)
	}
	return out, len(ls) > MaxListed
}

// Service serves one LAN link until its context ends.
type Service struct {
	Link   string
	MAC    [6]byte
	Plan   Plan
	Clock  clock.Clock
	Store  *LeaseFile // nil: leases kept in memory only
	Probe  func(ctx context.Context) ([]netip.Addr, error)
	Listen func() (*net.UDPConn, error)

	mu sync.Mutex
	st Status
}

// NewService makes the service with the real probe and socket.
func NewService(link string, mac [6]byte, p Plan, clk clock.Clock, store *LeaseFile) *Service {
	s := &Service{Link: link, MAC: mac, Plan: p, Clock: clk, Store: store}
	s.Probe = func(ctx context.Context) ([]netip.Addr, error) { return Probe(ctx, link, mac, p.Addr.Addr(), clk) }
	s.Listen = func() (*net.UDPConn, error) { return Listen(link, 67) }
	return s
}

// Status is the newest status.
func (s *Service) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.st
	st.Foreign = append([]string(nil), s.st.Foreign...)
	st.List = append([]LeaseView(nil), s.st.List...)
	return st
}

func (s *Service) set(f func(*Status)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(&s.st)
}

// Run probes until the link is clear, then serves; every Recheck the probe runs again, and a
// server it finds then is a warning (it is most likely a device on the box's own LAN, N-05 Q1).
func (s *Service) Run(ctx context.Context) {
	tick := s.Clock.NewTicker(Recheck)
	defer tick.Stop()
	for !s.clear(ctx) {
		select {
		case <-ctx.Done():
			return
		case <-tick.C():
		}
	}
	c, err := s.Listen()
	if err != nil {
		s.set(func(st *Status) { st.State = StateFailed })
		return
	}
	pool := &Pool{Start: s.Plan.Start, End: s.Plan.End, Self: s.Plan.Addr.Addr(), Lease: s.Plan.Lease, Now: s.Clock.Wall}
	if s.Store != nil {
		pool.Restore(s.Store.Load())
	}
	s.set(func(st *Status) { st.State = StateServing })
	s.keep(pool, false)
	done := make(chan struct{})
	go func() { s.serve(c, pool); close(done) }()
	s.watch(ctx, tick)
	_ = c.Close()
	<-done
}

// clear runs one probe before serving.
func (s *Service) clear(ctx context.Context) bool {
	s.set(func(st *Status) { st.State = StateProbing })
	ids, err := s.Probe(ctx)
	switch {
	case err != nil:
		s.set(func(st *Status) { st.State = StateUnknown })
		return false
	case len(ids) > 0:
		s.set(func(st *Status) { st.State, st.Foreign = StateForeign, names(ids) })
		return false
	}
	s.set(func(st *Status) { st.Foreign = nil })
	return true
}

func (s *Service) watch(ctx context.Context, tick clock.Ticker) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C():
		}
		if ids, err := s.Probe(ctx); err == nil {
			s.set(func(st *Status) { st.Foreign, st.Warning = names(ids), warning(ids) })
		}
	}
}

func warning(ids []netip.Addr) string {
	if len(ids) > 0 {
		return "foreign_server_seen"
	}
	return ""
}

func names(ids []netip.Addr) []string {
	out := make([]string, 0, len(ids))
	for _, a := range ids {
		out = append(out, a.String())
	}
	return out
}

// serve answers until the socket is closed.
func (s *Service) serve(c *net.UDPConn, pool *Pool) {
	h := &Handler{Plan: s.Plan, Pool: pool, Own: s.MAC}
	buf := make([]byte, maxMessage+1)
	for {
		n, _, err := c.ReadFromUDPAddrPort(buf)
		if err != nil {
			return
		}
		m, err := Parse(buf[:n])
		if err != nil {
			continue
		}
		s.set(func(st *Status) { st.Requests++ })
		out, to, ok := h.Handle(m)
		if ok {
			_, _ = c.WriteToUDPAddrPort(out, to)
		}
		if m.Type == Request || m.Type == Release || m.Type == Decline {
			s.keep(pool, true)
		}
	}
}

func (s *Service) keep(pool *Pool, save bool) {
	ls := pool.Leases()
	list, cut := views(slices.Clone(ls))
	s.set(func(st *Status) { st.Leases, st.List, st.Truncated = len(ls), list, cut })
	if save && s.Store != nil {
		s.Store.Save(ls)
	}
}
