//go:build !router

package upstream

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"time"

	"github.com/miekg/dns"

	"nmb/internal/clock"
)

// Bounds of the pool (brief N-12 4.1.2, 4.5.3).
const (
	Budget    = 3 * time.Second
	failHold  = time.Minute
	InFlight  = 256
	MaxServer = 4
)

// ErrNone is: no usable upstream (status no_upstream; the client gets SERVFAIL at once).
var ErrNone = errors.New("upstream: none usable")

// ErrBusy is: the in-flight bound is reached; the query is dropped and counted.
var ErrBusy = errors.New("upstream: busy")

// State of one upstream for the status.
type State struct {
	Addr    string `json:"addr"`
	State   string `json:"state"` // ok, failing
	Skipped string `json:"skipped,omitempty"`
}

type server struct {
	addr      netip.AddrPort
	failUntil clock.Mono
	last      clock.Mono
}

// Pool holds the upstreams in use; Set replaces them.
type Pool struct {
	Clock    clock.Clock
	Exchange func(ctx context.Context, to netip.AddrPort, q Question, deadline func(time.Duration) time.Time) (*dns.Msg, error)

	mu      sync.Mutex
	servers []*server
	skipped []State
	slots   chan struct{}
}

// Set takes the upstreams to use (the box's own addresses already left out by the caller,
// listed in skipped).
func (p *Pool) Set(addrs []netip.AddrPort, skipped []State) {
	p.mu.Lock()
	defer p.mu.Unlock()
	old := map[netip.AddrPort]*server{}
	for _, s := range p.servers {
		old[s.addr] = s
	}
	p.servers = p.servers[:0:0]
	for _, a := range addrs[:min(len(addrs), MaxServer)] {
		if s, ok := old[a]; ok {
			p.servers = append(p.servers, s)
		} else {
			p.servers = append(p.servers, &server{addr: a})
		}
	}
	p.skipped = skipped
}

// States is the status part.
func (p *Pool) States() []State {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.Clock.Mono()
	out := append([]State(nil), p.skipped...)
	for _, s := range p.servers {
		st := State{Addr: s.addr.String(), State: "ok"}
		if !s.failUntil.IsZero() && now.Before(s.failUntil) {
			st.State = "failing"
		}
		out = append(out, st)
	}
	return out
}

// order: the healthy ones, the one that answered last first; failing ones last.
func (p *Pool) order() []*server {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.Clock.Mono()
	var ok, bad []*server
	for _, s := range p.servers {
		if !s.failUntil.IsZero() && now.Before(s.failUntil) {
			bad = append(bad, s)
		} else {
			ok = append(ok, s)
		}
	}
	for i := 1; i < len(ok); i++ {
		for j := i; j > 0 && ok[j].last.After(ok[j-1].last); j-- {
			ok[j], ok[j-1] = ok[j-1], ok[j]
		}
	}
	return append(ok, bad...)
}

func (p *Pool) mark(s *server, good bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if good {
		s.last, s.failUntil = p.Clock.Mono(), clock.Mono{}
	} else {
		s.failUntil = p.Clock.Mono().Add(failHold)
	}
}

// Forward asks the upstreams in order within the budget; SERVFAIL or REFUSED tries the next one,
// and the last answer is passed on when none is better.
func (p *Pool) Forward(ctx context.Context, q Question) (*dns.Msg, error) {
	order := p.order()
	if len(order) == 0 {
		return nil, ErrNone
	}
	if !p.take() {
		return nil, ErrBusy
	}
	defer func() { <-p.slots }()
	ctx, cancel := p.Clock.WithTimeout(ctx, Budget)
	defer cancel()
	end, _ := ctx.Deadline()
	deadline := func(d time.Duration) time.Time { return minTime(p.Clock.Wall().Add(d), end) }
	var last *dns.Msg
	for _, s := range order {
		a, err := p.Exchange(ctx, s.addr, q, deadline)
		p.mark(s, err == nil && a.Rcode != dns.RcodeServerFailure)
		if err == nil && a.Rcode != dns.RcodeServerFailure && a.Rcode != dns.RcodeRefused {
			return a, nil
		}
		if err == nil {
			last = a
		}
		if ctx.Err() != nil {
			break
		}
	}
	if last != nil {
		return last, nil
	}
	return nil, errNoAnswer
}

func (p *Pool) take() bool {
	p.mu.Lock()
	if p.slots == nil {
		p.slots = make(chan struct{}, InFlight)
	}
	slots := p.slots
	p.mu.Unlock()
	select {
	case slots <- struct{}{}:
		return true
	default:
		return false
	}
}

func minTime(a, b time.Time) time.Time {
	if !b.IsZero() && b.Before(a) {
		return b
	}
	return a
}
