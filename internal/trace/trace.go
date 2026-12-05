// Package trace is the owner's traceroute (package G3a; Python reference speed/traceroute.py):
// a hop-by-hop trace to one destination with UDP or ICMP probes, bounded in hops, probes per hop,
// the wait of each probe and the whole run's time, and stoppable. The probes go out over
// datagram sockets that need no capability (probe_linux.go): the daemon never gets a raw socket
// and never runs an outside traceroute tool.
//
// Values that were not measured are absent: a hop that did not answer has no address and no
// round trip, never 0 or "*". Hop and run states are codes; the page translates them.
package trace

import (
	"context"
	"errors"
	"net/netip"
	"time"
)

// Methods (the probe kind). Python's TCP method needs a raw socket and is not offered.
const (
	MethodUDP  = "udp"
	MethodICMP = "icmp"
)

// Address families asked for (Python's ip_version).
const (
	FamilyAuto = "auto"
	FamilyV4   = "ipv4"
	FamilyV6   = "ipv6"
)

// Bounds (Python: 1..64 hops, default 30; three probes a hop).
const (
	MinHops        = 1
	MaxHops        = 64
	DefaultHops    = 30
	ProbesPerHop   = 3
	ProbeWait      = time.Second
	RunLimit       = 3 * time.Minute
	resolveLimit   = 5 * time.Second
	maxTargetBytes = 253
	maxLabelBytes  = 63
)

// Kind is the reply kind a probe can end with.
type Kind uint8

const (
	KindNone         Kind = iota // no answer within ProbeWait
	KindTimeExceeded             // a router on the way answered
	KindReached                  // the destination answered (echo reply, or port unreachable to UDP)
	KindUnreachable              // a router said the destination cannot be reached
)

// Reply is what one probe got.
type Reply struct {
	Kind Kind
	From netip.Addr
	RTT  time.Duration
}

// Prober sends one probe with the given hop limit and waits for its answer (at most ProbeWait).
// seq tells the probes of one run apart.
type Prober interface {
	Probe(ctx context.Context, ttl int, seq uint16) (Reply, error)
	Close() error
}

// Opener opens a prober of method toward dst.
type Opener func(method string, dst netip.Addr) (Prober, error)

// Hop types (Python's classify_hop_type), and the end codes of a hop.
const (
	TypeTarget  = "target"
	TypeLAN     = "lan"
	TypeCGNAT   = "cgnat"
	TypePublic  = "public"
	TypeTimeout = "timeout"
	NoteUnreach = "unreachable"
)

// Hop is one hop as the answers show it.
type Hop struct {
	N      int       `json:"hop"`
	IP     string    `json:"ip,omitempty"`
	RTTms  []float64 `json:"rtt_ms"`
	Lost   int       `json:"lost"`
	Sent   int       `json:"sent"`
	Type   string    `json:"type"`
	Reason string    `json:"reason,omitempty"`
}

// errNoProbe: the prober failed on every probe of a hop with a local error.
var errNoProbe = errors.New("trace: the probe could not be sent")

// cgnat is RFC 6598's shared address space.
var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// classify is the hop type of addr on a trace to dst.
func classify(addr, dst netip.Addr) string {
	switch {
	case !addr.IsValid():
		return TypeTimeout
	case addr == dst:
		return TypeTarget
	case addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast():
		return TypeLAN
	case addr.Is4() && cgnat.Contains(addr):
		return TypeCGNAT
	}
	return TypePublic
}

// walk traces dst with p up to maxHops, giving each finished hop to onHop. It ends at the
// destination, at an unreachable answer, at maxHops, or when ctx ends (ctx's error).
func walk(ctx context.Context, p Prober, dst netip.Addr, maxHops int, onHop func(Hop)) (bool, error) {
	seq := uint16(0)
	for ttl := MinHops; ttl <= maxHops; ttl++ {
		h, end, err := oneHop(ctx, p, dst, ttl, &seq)
		if err != nil {
			return false, err
		}
		onHop(h)
		if end {
			return h.Type == TypeTarget, nil
		}
	}
	return false, nil
}

// oneHop sends ProbesPerHop probes with hop limit ttl; end says the trace is over.
func oneHop(ctx context.Context, p Prober, dst netip.Addr, ttl int, seq *uint16) (Hop, bool, error) {
	h := Hop{N: ttl, RTTms: []float64{}}
	var from netip.Addr
	end, failed := false, 0
	for i := 0; i < ProbesPerHop; i++ {
		if err := ctx.Err(); err != nil {
			return h, false, err
		}
		*seq++
		r, err := p.Probe(ctx, ttl, *seq)
		h.Sent++
		if err != nil {
			if ctx.Err() != nil {
				return h, false, ctx.Err()
			}
			failed++
			h.Lost++
			continue
		}
		if r.Kind == KindNone {
			h.Lost++
			continue
		}
		if !from.IsValid() {
			from = r.From
		}
		h.RTTms = append(h.RTTms, millis(r.RTT))
		end = end || r.Kind == KindReached || r.Kind == KindUnreachable
		if r.Kind == KindUnreachable {
			h.Reason = NoteUnreach
		}
	}
	if failed == ProbesPerHop {
		return h, false, errNoProbe
	}
	if from.IsValid() {
		h.IP = from.String()
	}
	h.Type = classify(from, dst)
	return h, end, nil
}

// millis is d in milliseconds with three decimals.
func millis(d time.Duration) float64 {
	const usPerMs = 1000
	return float64(d.Microseconds()) / usPerMs
}
