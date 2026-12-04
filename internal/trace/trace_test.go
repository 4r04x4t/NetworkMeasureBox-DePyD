package trace

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"testing"
	"time"

	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/reserved"
)

func TestMain(m *testing.M) { host.Main(m) }

var (
	dst    = reserved.IPv4(reserved.BlockBoxWAN, 9)
	router = reserved.IPv4(reserved.BlockISP, 1)
)

// path answers by hop: hops[ttl-1] is the reply of every probe with that limit; past the end
// no answer. block makes every probe wait for ctx.
type path struct {
	hops  []Reply
	block bool
	fail  bool

	mu   sync.Mutex
	seqs []uint16
}

func (p *path) Probe(ctx context.Context, ttl int, seq uint16) (Reply, error) {
	p.mu.Lock()
	p.seqs = append(p.seqs, seq)
	p.mu.Unlock()
	switch {
	case p.block:
		<-ctx.Done()
		return Reply{}, ctx.Err()
	case p.fail:
		return Reply{}, errors.New("send failed")
	case ttl <= len(p.hops):
		return p.hops[ttl-1], nil
	}
	return Reply{}, nil
}

func (p *path) Close() error { return nil }

func collect(t *testing.T, p Prober, maxHops int) ([]Hop, bool, error) {
	t.Helper()
	var hops []Hop
	ok, err := walk(context.Background(), p, dst, maxHops, func(h Hop) { hops = append(hops, h) })
	return hops, ok, err
}

func TestWalkEndsAtTheDestination(t *testing.T) {
	p := &path{hops: []Reply{{Kind: KindTimeExceeded, From: router, RTT: 1500 * time.Microsecond},
		{Kind: KindReached, From: dst, RTT: 9 * time.Millisecond}, {Kind: KindReached, From: dst}}}
	hops, ok, err := collect(t, p, 30)
	if err != nil || !ok || len(hops) != 2 {
		t.Fatalf("hops %d reached %v err %v", len(hops), ok, err)
	}
	if hops[0].IP != router.String() || hops[0].Type != TypePublic || hops[0].RTTms[0] != 1.5 || hops[0].Sent != ProbesPerHop {
		t.Fatalf("hop 1: %+v", hops[0])
	}
	if hops[1].Type != TypeTarget || len(p.seqs) != 2*ProbesPerHop {
		t.Fatalf("hop 2: %+v, probes %d", hops[1], len(p.seqs))
	}
}

// A silent hop has no address and no round trip (never "*" or 0: honest data).
func TestSilentHopHasNoValues(t *testing.T) {
	hops, ok, err := collect(t, &path{}, 3)
	if err != nil || ok || len(hops) != 3 {
		t.Fatalf("hops %d reached %v err %v", len(hops), ok, err)
	}
	h := hops[0]
	if h.IP != "" || len(h.RTTms) != 0 || h.Lost != ProbesPerHop || h.Type != TypeTimeout {
		t.Fatalf("silent hop: %+v", h)
	}
}

func TestUnreachableEndsTheWalk(t *testing.T) {
	p := &path{hops: []Reply{{Kind: KindUnreachable, From: router}}}
	hops, ok, err := collect(t, p, 30)
	if err != nil || ok || len(hops) != 1 || hops[0].Reason != NoteUnreach {
		t.Fatalf("hops %+v reached %v err %v", hops, ok, err)
	}
}

func TestSequencesAreDistinct(t *testing.T) {
	p := &path{}
	if _, _, err := collect(t, p, MaxHops); err != nil {
		t.Fatal(err)
	}
	seen := map[uint16]bool{}
	for _, s := range p.seqs {
		if seen[s] || s == 0 || int(s) > MaxHops*ProbesPerHop {
			t.Fatalf("sequence %d repeated or out of range", s)
		}
		seen[s] = true
	}
}

func TestProbeThatCannotBeSentFails(t *testing.T) {
	if _, _, err := collect(t, &path{fail: true}, 5); !errors.Is(err, errNoProbe) {
		t.Fatalf("err %v", err)
	}
}

func TestClassify(t *testing.T) {
	cases := map[string]string{"10.1.2.3": TypeLAN, "100.64.1.1": TypeCGNAT, "8.8.8.8": TypePublic,
		"192.0.2.9": TypeTarget, "fe80::1": TypeLAN, "2001:4860::8888": TypePublic, "127.0.0.1": TypeLAN}
	for a, want := range cases {
		if got := classify(netip.MustParseAddr(a), dst); got != want {
			t.Errorf("%s: %s, want %s", a, got, want)
		}
	}
	if classify(netip.Addr{}, dst) != TypeTimeout {
		t.Error("no address is not a timeout")
	}
}

func TestRequestCheck(t *testing.T) {
	ok := Request{Target: reserved.Host("trace"), Method: MethodICMP, MaxHops: 30, Family: FamilyAuto}
	if err := ok.Check(); err != nil {
		t.Fatal(err)
	}
	bad := map[string]func(*Request){
		"option":     func(r *Request) { r.Target = "-n" },
		"shell":      func(r *Request) { r.Target = "a;b" },
		"space":      func(r *Request) { r.Target = "a b" },
		"url":        func(r *Request) { r.Target = "http://x/" },
		"empty":      func(r *Request) { r.Target = "" },
		"long label": func(r *Request) { r.Target = string(make([]byte, 64)) },
		"multicast":  func(r *Request) { r.Target = "224.0.0.1" },
		"zero":       func(r *Request) { r.Target = "0.0.0.0" },
		"zone":       func(r *Request) { r.Target = "fe80::1%eth0" },
		"tcp":        func(r *Request) { r.Method = "tcp" },
		"hops low":   func(r *Request) { r.MaxHops = 0 },
		"hops high":  func(r *Request) { r.MaxHops = MaxHops + 1 },
		"family":     func(r *Request) { r.Family = "ipv5" },
	}
	for name, f := range bad {
		r := ok
		f(&r)
		if r.Check() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestDestinationFamily(t *testing.T) {
	res := func(_ context.Context, network, _ string) ([]netip.Addr, error) {
		if network == "ip4" {
			return []netip.Addr{netip.MustParseAddr("::ffff:192.0.2.1")}, nil
		}
		return []netip.Addr{netip.MustParseAddr("ff02::1"), netip.MustParseAddr("2001:db8::1")}, nil
	}
	ctx := context.Background()
	if a, err := destination(ctx, res, Request{Target: reserved.Host("x"), Family: FamilyV4}); err != nil || a.String() != "192.0.2.1" {
		t.Fatalf("v4: %v %v", a, err)
	}
	if a, err := destination(ctx, res, Request{Target: reserved.Host("x"), Family: FamilyV6}); err != nil || a.String() != "2001:db8::1" {
		t.Fatalf("v6 (multicast skipped): %v %v", a, err)
	}
	if _, err := destination(ctx, res, Request{Target: "192.0.2.1", Family: FamilyV6}); !errors.Is(err, ErrNoFamily) {
		t.Fatalf("literal of the other family: %v", err)
	}
}

func literalResolver(context.Context, string, string) ([]netip.Addr, error) {
	return nil, errors.New("no names in this test")
}

func newService(t *testing.T, p Prober) (*Service, *fake.FakeClock) {
	t.Helper()
	clk := fake.New(time.Unix(1_800_000_000, 0), time.UTC)
	s, err := New(clk, func(string, netip.Addr) (Prober, error) { return p, nil }, literalResolver)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s, clk
}

// waitEnd waits for the running trace's goroutine (the test's own deadline bounds a hang).
func waitEnd(t *testing.T, s *Service) Snapshot {
	t.Helper()
	s.mu.Lock()
	done := s.done
	s.mu.Unlock()
	if done != nil {
		<-done
	}
	v, _ := s.Latest()
	return v
}

var req = Request{Target: "192.0.2.9", Method: MethodUDP, MaxHops: 30, Family: FamilyAuto}

func TestServiceRunsOneAtATimeAndStops(t *testing.T) {
	s, _ := newService(t, &path{block: true})
	first, err := s.Start(req)
	if err != nil || first.State != StateRunning || first.ID != 1 {
		t.Fatalf("start: %+v %v", first, err)
	}
	if _, err := s.Start(req); !errors.Is(err, ErrBusy) {
		t.Fatalf("second start: %v", err)
	}
	if v, err := s.Stop(); err != nil || v.State != StateStopping {
		t.Fatalf("stop: %+v %v", v, err)
	}
	v := waitEnd(t, s)
	if v.State != StateCancelled || v.End != EndStopped || v.Address != dst.String() {
		t.Fatalf("after stop: %+v", v)
	}
	if _, err := s.Stop(); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("stop when idle: %v", err)
	}
}

func TestServiceTimeLimit(t *testing.T) {
	s, clk := newService(t, &path{block: true})
	if _, err := s.Start(req); err != nil {
		t.Fatal(err)
	}
	if err := clk.BlockUntilPending(1, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	clk.Advance(RunLimit)
	if v := waitEnd(t, s); v.State != StateDone || v.End != EndTimeLimit {
		t.Fatalf("after the limit: %+v", v)
	}
}

func TestServiceReachedAndResolveFailure(t *testing.T) {
	s, _ := newService(t, &path{hops: []Reply{{Kind: KindReached, From: dst}}})
	if _, err := s.Start(req); err != nil {
		t.Fatal(err)
	}
	v := waitEnd(t, s)
	if v.State != StateDone || v.End != EndReached || !v.Reached || len(v.Hops) != 1 {
		t.Fatalf("reached: %+v", v)
	}
	if _, ok := s.Get(v.ID); !ok {
		t.Fatal("the newest run is not found by id")
	}
	r := req
	r.Target = reserved.Host("name")
	if _, err := s.Start(r); err != nil {
		t.Fatal(err)
	}
	if v := waitEnd(t, s); v.State != StateFailed || v.End != "resolve" || v.Address != "" {
		t.Fatalf("resolve failure: %+v", v)
	}
	if _, ok := s.Get(v.ID); ok {
		t.Fatal("an older run is still found")
	}
}
