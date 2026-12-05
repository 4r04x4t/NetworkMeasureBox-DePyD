//go:build !router

// Package serve answers DNS queries for the blocker (brief N-12 4.1, 4.4): the pipeline from a
// raw query to the answer, and the UDP and TCP loops with their bounds.
package serve

import (
	"context"
	"errors"
	"net/netip"
	"sync/atomic"

	"github.com/miekg/dns"

	"nmb/internal/adblock/cache"
	"nmb/internal/adblock/match"
	"nmb/internal/adblock/upstream"
	"nmb/internal/adblock/wire"
	"nmb/internal/clock"
)

// Policy is one snapshot of how to answer (swapped whole).
type Policy struct {
	Blocking bool         // off or paused: everything is forwarded
	PausedTo clock.Mono   // zero: no pause
	NXDomain bool         // blocking_mode nxdomain
	Rules    *match.Rules // nil: nothing blocked
	Special  wire.SpecialRules
	Records  Records // the owner's local names (package G4a); nil: none
}

// Forwarder is the upstream pool (upstream.Pool; a fake in tests).
type Forwarder interface {
	Forward(ctx context.Context, q upstream.Question) (*dns.Msg, error)
}

// Handler is the pipeline; safe for concurrent use.
type Handler struct {
	Clock  clock.Clock
	Cache  *cache.Cache
	Up     Forwarder
	Policy atomic.Pointer[Policy]
	Stats  *Stats
	// Limit is the per-client rate (nil: none); Allowed is the source check (nil: any source),
	// true for an address of a served segment (package SEC-FLOOD).
	Limit   *ClientLimit
	Allowed func(netip.Addr) bool
	// Owner is true for a source in one of the owner's segments (not a guest one); nil: none,
	// so local records are answered to nobody (package G4a).
	Owner func(netip.Addr) bool
	// Query is the query statistics (G4b); nil: none kept.
	Query *QueryStats
	// Log is the query log (ADB-LISTS); nil: none kept.
	Log *QueryLog
}

// Answer gives the packed answer to raw, or nil (dropped), for an unknown source.
func (h *Handler) Answer(ctx context.Context, raw []byte, tcp bool) []byte {
	return h.AnswerFrom(ctx, raw, tcp, netip.Addr{})
}

// AnswerFrom is Answer for a query from the source from.
func (h *Handler) AnswerFrom(ctx context.Context, raw []byte, tcp bool, from netip.Addr) []byte {
	q, v := wire.Read(raw)
	switch v {
	case wire.Drop:
		h.Stats.Dropped.Add(1)
		return nil
	case wire.Answer:
		return pack(wire.Reply(q, q.Rcode, 0), q, tcp)
	}
	h.Stats.count(OutQuery)
	m, out, why := h.decide(ctx, q, from)
	h.Stats.count(out)
	now := h.Clock.Wall()
	h.Query.Note(q.Name, out == OutBlocked, from, now)
	if why == match.KindNone {
		why = outcomeWord(out)
	}
	h.Log.Add(now, from, q.Name, q.Type, out == OutBlocked, why)
	return pack(m, q, tcp)
}

// decide answers q; why is the rule kind that decided (match.KindNone: no rule did).
func (h *Handler) decide(ctx context.Context, q wire.Query, from netip.Addr) (*dns.Msg, Outcome, string) {
	p := h.Policy.Load()
	if p == nil {
		p = &Policy{}
	}
	if q.Type == dns.TypeANY {
		// RFC 8482 lets a server refuse ANY; it is the usual amplification query.
		h.Stats.RefusedAny.Add(1)
		return wire.Reply(q, dns.RcodeRefused, 0), OutLocal, match.KindNone
	}
	if m, ok := wire.Special(q, p.Special); ok {
		return m, OutLocal, match.KindNone
	}
	if m, ok := h.local(p, q, from); ok {
		return m, OutLocal, match.KindNone
	}
	why := match.KindNone
	if h.blocking(p) {
		var blocked bool
		if blocked, why = p.Rules.Decide(q.Name); blocked {
			return wire.Sinkhole(q, p.NXDomain), OutBlocked, why
		}
	}
	m, out := h.forward(ctx, q)
	return m, out, why
}

// forward answers q from the cache or the upstream pool.
func (h *Handler) forward(ctx context.Context, q wire.Query) (*dns.Msg, Outcome) {
	key := keyOf(q)
	if m, ok := h.Cache.Get(key); ok {
		return forClient(m, q), OutCache
	}
	a, err := h.Up.Forward(ctx, upstream.Question{Name: q.Msg.Question[0].Name, Type: q.Type, Class: dns.ClassINET,
		RD: q.Msg.RecursionDesired, CD: q.Msg.CheckingDisabled, AD: q.Msg.AuthenticatedData, DO: q.DO})
	switch {
	case errors.Is(err, upstream.ErrBusy):
		return wire.Reply(q, dns.RcodeServerFailure, wire.EDENetwork), OutBusy
	case err != nil:
		return wire.Reply(q, dns.RcodeServerFailure, wire.EDENetwork), OutFailed
	}
	h.Cache.Put(key, a)
	return forClient(a, q), OutForwarded
}

func (h *Handler) blocking(p *Policy) bool {
	if !p.Blocking {
		return false
	}
	return p.PausedTo.IsZero() || !h.Clock.Mono().Before(p.PausedTo)
}

func keyOf(q wire.Query) cache.Key {
	m := q.Msg
	return cache.Key{Name: q.Name, Type: q.Type, Class: dns.ClassINET, RD: m.RecursionDesired, CD: m.CheckingDisabled,
		AD: m.AuthenticatedData, EDNS: q.EDNS, DO: q.DO}
}

// forClient is an upstream or cached answer for this client: its ID and question bytes, RD and
// CD echoed, AD only when it set AD or DO, the OPT rebuilt (N12-R2; brief N-12 4.5.5).
func forClient(a *dns.Msg, q wire.Query) *dns.Msg {
	r := wire.Reply(q, a.Rcode, 0)
	r.Authoritative = a.Authoritative
	r.AuthenticatedData = a.AuthenticatedData && (q.Msg.AuthenticatedData || q.DO)
	r.Answer, r.Ns = a.Answer, a.Ns
	for _, rr := range a.Extra {
		if rr.Header().Rrtype != dns.TypeOPT {
			r.Extra = append(r.Extra, rr)
		}
	}
	return r
}

func pack(m *dns.Msg, q wire.Query, tcp bool) []byte {
	b, err := wire.Pack(m, q, tcp)
	if err != nil {
		return nil
	}
	return b
}
