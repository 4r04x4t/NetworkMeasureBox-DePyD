//go:build !router

package llmbundle

import (
	"context"
	"net/netip"
	"sync"
	"time"
)

// The active probes of a fresh bundle, run at once under one deadline (activeLimit). Each one's
// error stays its own: a section whose probe failed says "not available: <reason>".

// The probes' destination (Python's 1.1.1.1 for MTR and path MTU) and the DNS matrix.
const (
	probeTarget = "1.1.1.1"
	roleGateway = "Local Gateway"
	roleISPHop  = "ISP First Hop"
)

// resolver is one row of the DNS matrix.
type resolver struct{ addr, label, role string }

func publicResolvers() []resolver {
	return []resolver{
		{"1.1.1.1", "Cloudflare DNS", "Public Anycast"},
		{"8.8.8.8", "Google Public DNS", "Public Anycast"},
		{"9.9.9.9", "Quad9 Secure DNS", "Public Filtered / DNSSEC"},
	}
}

// MTRHop is one hop of a multi-sample trace (times in ms; Addr invalid: no answer).
type MTRHop struct {
	N                            int
	Addr                         netip.Addr
	Sent, Lost                   int
	Last, Avg, Best, Worst, SDev float64
}

// MTRResult is a multi-sample trace.
type MTRResult struct {
	Target netip.Addr
	Cycles int
	Hops   []MTRHop
	// Loaded: a speed test ran at the start or the end (nil: not known).
	Loaded *bool
}

// PMTUResult is the path MTU found with DF-set pings.
type PMTUResult struct {
	PMTU     int    // 0 unknown
	Evidence string // one of the pmtu* codes
}

// Path MTU evidence codes.
const (
	PMTUPassed    = "passed"      // a size answered
	PMTUFragNeed  = "frag_needed" // a router said the MTU
	PMTUNoAnswer  = "no_answer"   // the target answered no ping at all
	PMTUNoEvidenc = "no_evidence" // small pings answered, large ones vanished without a reason
)

// STUNResult is the public mapping of a UDP socket.
type STUNResult struct {
	Mapped  netip.AddrPort
	Server  string
	Mapping string // "endpoint-independent", "endpoint-dependent (symmetric)", "unknown"
}

// DNSAnswer is one resolver's cold and warm answer.
type DNSAnswer struct {
	Cold, Warm time.Duration
	AD         bool
	Rcode      int
	Answers    int
}

// dnsRow is one resolver's result.
type dnsRow struct {
	resolver
	ans DNSAnswer
	err error
}

// active are the probes' results.
type active struct {
	ran          bool
	at           time.Time
	mtr          MTRResult
	mtrErr       error
	pmtu         PMTUResult
	pmtuErr      error
	stun         STUNResult
	stunErr      error
	dns          []dnsRow
	intercept    bool
	interceptErr error
}

func runActive(ctx context.Context, p Probes, gw netip.Addr, at time.Time) active {
	a := active{ran: true, at: at}
	dst := netip.MustParseAddr(probeTarget)
	var wg sync.WaitGroup
	wg.Go(func() { a.mtr, a.mtrErr = loadedMTR(ctx, p, dst) })
	wg.Go(func() { a.pmtu, a.pmtuErr = call(ctx, p.PMTU, dst) })
	wg.Go(func() { a.stun, a.stunErr = call0(ctx, p.STUN) })
	wg.Go(func() { a.intercept, a.interceptErr = call0(ctx, p.Intercept) })
	wg.Go(func() { a.dns = dnsMatrix(ctx, p.DNS, gw) })
	wg.Wait()
	return a
}

// call runs one probe towards dst; a missing probe or a fault in it is its error, never the
// daemon's crash.
func call[T any](ctx context.Context, f func(context.Context, netip.Addr) (T, error), dst netip.Addr) (T, error) {
	if f == nil {
		var zero T
		return zero, errNoSource
	}
	return call0(ctx, func(ctx context.Context) (T, error) { return f(ctx, dst) })
}

func call0[T any](ctx context.Context, f func(context.Context) (T, error)) (out T, err error) {
	if f == nil {
		return out, errNoSource
	}
	defer func() {
		if recover() != nil { // a probe's fault is reported in its section
			var zero T
			out, err = zero, errPanic
		}
	}()
	return f(ctx)
}

// dnsMatrix asks the gateway and the public resolvers at once.
func dnsMatrix(ctx context.Context, ask func(context.Context, netip.Addr) (DNSAnswer, error), gw netip.Addr) []dnsRow {
	rs := publicResolvers()
	if gw.IsValid() {
		rs = append([]resolver{{gw.String(), "Local Gateway / DHCP DNS", "LAN Cache"}}, rs...)
	}
	out := make([]dnsRow, len(rs))
	var wg sync.WaitGroup
	for i, r := range rs {
		out[i].resolver = r
		wg.Go(func() { out[i].ans, out[i].err = call(ctx, ask, netip.MustParseAddr(r.addr)) })
	}
	wg.Wait()
	return out
}

// loadedMTR runs the MTR and notes whether a speed test ran at its start or its end.
func loadedMTR(ctx context.Context, p Probes, dst netip.Addr) (MTRResult, error) {
	var before bool
	if p.Busy != nil {
		before = p.Busy()
	}
	r, err := call(ctx, p.MTR, dst)
	if p.Busy != nil {
		loaded := before || p.Busy()
		r.Loaded = &loaded
	}
	return r, err
}
