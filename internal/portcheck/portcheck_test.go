package portcheck

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"nmb/internal/testbed/tier"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/reserved"
)

func TestMain(m *testing.M) { host.Main(m) }

// far is one fake outside end: answer bytes after the request, or a dial error, or a hang.
type far struct {
	answer int
	err    error
	hang   bool
}

// world dials the fake ends by port over in-memory pipes. The fake clock does not move while a
// probe runs, so every probe takes the 1 ms floor and a rate is its bytes times 8000.
type world map[int]far

func (w world) dial(ctx context.Context, _, addr string) (net.Conn, error) {
	_, p, _ := net.SplitHostPort(addr)
	port, _ := strconv.Atoi(p)
	f, ok := w[port]
	switch {
	case !ok:
		return nil, errors.New("no route")
	case f.err != nil:
		return nil, f.err
	case f.hang:
		<-ctx.Done()
		return nil, ctx.Err()
	}
	box, end := net.Pipe()
	go serve(end, port, f.answer)
	return box, nil
}

func serve(c net.Conn, port, answer int) {
	defer func() { _ = c.Close() }()
	r := bufio.NewReader(c)
	if port == 53 {
		var head [2]byte
		if _, err := io.ReadFull(r, head[:]); err != nil {
			return
		}
		if _, err := io.ReadFull(r, make([]byte, binary.BigEndian.Uint16(head[:]))); err != nil {
			return
		}
		_, _ = c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(answer)), make([]byte, answer)...)) // #nosec G115 -- test sizes
		return
	}
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		if line == "\r\n" {
			break
		}
	}
	_, _ = c.Write(make([]byte, answer))
}

func table() []Target {
	return []Target{{80, reserved.Host("web")}, {443, reserved.Host("tls")}, {53, reserved.Host("dns")}, {22, reserved.Host("ssh")}}
}

func newService(t *testing.T, w world) (*Service, *fake.FakeClock) {
	t.Helper()
	clk := fake.New(time.Unix(1_800_000_000, 0), time.UTC)
	s, err := New(clk, w.dial, table())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s, clk
}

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

func waitResults(t *testing.T, s *Service, n int) {
	t.Helper()
	for hung := tier.RealDeadline(t, 10*time.Second); hung.Err() == nil; runtime.Gosched() {
		if v, _ := s.Latest(); len(v.Results) >= n {
			return
		}
	}
	t.Fatalf("no %d results", n)
}

func byPort(v Snapshot) map[int]Result {
	m := map[int]Result{}
	for _, r := range v.Results {
		m[r.Port] = r
	}
	return m
}

// TestRunComparesWithTheBaseline: 443 is the baseline; a port far under 60 % of it is
// throttled, a refused one blocked, an unknown error an error; the baseline comes first, then the table's order.
func TestRunComparesWithTheBaseline(t *testing.T) {
	s, _ := newService(t, world{443: {answer: 10000}, 80: {answer: 1000}, 53: {answer: 12000},
		22: {err: &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}}})
	if _, err := s.Start(); err != nil {
		t.Fatal(err)
	}
	v := waitEnd(t, s)
	if v.State != StateDone || len(v.Results) != 4 || v.Results[0].Port != 443 || v.Results[1].Port != 80 || v.Results[3].Port != 22 {
		t.Fatalf("%+v", v)
	}
	checkBaselineVerdicts(t, byPort(v))
}

// checkBaselineVerdicts: 443 is its own baseline, 80 throttled, 53 fine, 22 blocked.
func checkBaselineVerdicts(t *testing.T, m map[int]Result) {
	t.Helper()
	if r := m[443]; r.Verdict != VerdictOK || *r.Ratio != 1 || *r.BaselineBPS != *r.BPS {
		t.Errorf("baseline: %+v", r)
	}
	if r := m[80]; r.Verdict != VerdictThrottled || *r.Ratio >= throttledRatio || r.Endpoint != net.JoinHostPort(reserved.Host("web"), "80") {
		t.Errorf("80: %+v", r)
	}
	if r := m[53]; r.Verdict != VerdictOK || *r.BPS != (2+12000)*8000 {
		t.Errorf("53: %+v", r)
	}
	if r := m[22]; r.Verdict != VerdictBlocked || r.BPS != nil || r.Ratio != nil {
		t.Errorf("22: %+v", r)
	}
}

// TestNoBaselineIsUnknown: without a rate on 443 nothing is made up: the ports that answered
// are unknown, with their own rate and no ratio or baseline.
func TestNoBaselineIsUnknown(t *testing.T) {
	s, _ := newService(t, world{443: {err: errors.New("network is unreachable")}, 80: {answer: 10}, 53: {answer: 10}})
	if _, err := s.Start(); err != nil {
		t.Fatal(err)
	}
	m := byPort(waitEnd(t, s))
	if r := m[443]; r.Verdict != VerdictError || r.BaselineBPS != nil {
		t.Errorf("443: %+v", r)
	}
	for _, p := range []int{80, 53} {
		if r := m[p]; r.Verdict != VerdictUnknown || r.BPS == nil || r.Ratio != nil || r.BaselineBPS != nil {
			t.Errorf("%d: %+v", p, r)
		}
	}
	if r := m[22]; r.Verdict != VerdictError {
		t.Errorf("22: %+v", r)
	}
}

// TestHangIsBlockedAndStopEnds: a dial that does not complete within ConnectLimit is blocked;
// one check at a time; stop ends a run at once and keeps what was done.
func TestHangIsBlockedAndStopEnds(t *testing.T) {
	s, clk := newService(t, world{443: {answer: 100}, 80: {hang: true}, 53: {hang: true}})
	first, err := s.Start()
	if err != nil || first.State != StateRunning {
		t.Fatal(first, err)
	}
	if _, err := s.Start(); !errors.Is(err, ErrBusy) {
		t.Fatalf("second start: %v", err)
	}
	waitResults(t, s, 1)                                            // the baseline
	if err := clk.BlockUntilPending(2, 5*time.Second); err != nil { // the run's and 80's dial limit
		t.Fatal(err)
	}
	clk.Advance(ConnectLimit)
	waitResults(t, s, 2)
	if err := clk.BlockUntilPending(2, 5*time.Second); err != nil { // now 53's
		t.Fatal(err)
	}
	if v, err := s.Stop(); err != nil || v.State != StateStopping {
		t.Fatalf("stop: %+v %v", v, err)
	}
	v := waitEnd(t, s)
	if v.State != StateCancelled || len(v.Results) != 2 || byPort(v)[80].Verdict != VerdictBlocked {
		t.Fatalf("after stop: %+v", v)
	}
	if _, err := s.Stop(); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("stop when idle: %v", err)
	}
	if _, ok := s.Get(first.ID); !ok {
		t.Fatal("the newest run is not found")
	}
}

// TestFixedTable: the table is Python's, port by port, and every host is fixed in the code (no
// request can name one); the HTTP probe names only the table's host.
func TestFixedTable(t *testing.T) {
	var ports []string
	for _, x := range Targets() {
		ports = append(ports, strconv.Itoa(x.Port))
		if x.Host == "" {
			t.Errorf("port %d has no host", x.Port)
		}
	}
	if got := strings.Join(ports, ","); got != "80,443,8080,8443,53,22,5060,6881" {
		t.Fatal(got)
	}
	if _, err := New(fake.New(time.Unix(0, 0), time.UTC), world{}.dial, []Target{{80, "x"}}); err == nil {
		t.Fatal("a table without the baseline port was taken")
	}
}
