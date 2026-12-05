//go:build !router

package iperfsrv

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/speed/iperf3/client"
	"nmb/internal/speed/iperf3/proto"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/tier"
)

func TestMain(m *testing.M) { host.Main(m) }

// upstream is the system's iperf3, the interop partner (Ubuntu 3.16 on the PC and the laptop).
const upstream = "/usr/bin/iperf3"

func random(p []byte) error { _, err := rand.Read(p); return err }

// serve runs a server on a loopback port; allowed decides the peers.
func serve(t *testing.T, allowed func(netip.Addr) bool) (*Server, string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := New(Deps{Clock: clock.New(nil, nil), Allowed: allowed, CPU: ProcessCPU})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = s.Serve(ctx, ln); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return s, ln.Addr().String()
}

func loopbackOnly(a netip.Addr) bool { return LANPeer(a, nil) }

func runClient(t *testing.T, addr string, reverse bool, streams int) (client.Measurement, error) {
	t.Helper()
	cfg := client.Config{Address: addr, Reverse: reverse, Streams: streams, Duration: 2 * time.Second, BlockSize: 128 << 10,
		RecvBuffer: 128 << 10, MaxResults: 64 << 10, ClientVersion: "NetworkMeasureBox/test"}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return client.Run(ctx, cfg, client.Deps{Dial: (&net.Dialer{}).DialContext, Clock: clock.New(nil, nil), Random: random})
}

// G3C-01: the box's own iPerf3 client measures against the server both ways, with the
// server's result object read by the client's strict decoder (ids, bytes, times, CPU).
func TestOwnClientBothWays(t *testing.T) {
	s, addr := serve(t, loopbackOnly)
	for _, rev := range []bool{false, true} {
		waitIdle(t, s)
		m, err := runClient(t, addr, rev, 3)
		if err != nil {
			t.Fatalf("reverse=%v: %v", rev, err)
		}
		checkServerResults(t, m)
	}
	waitIdle(t, s)
	if st := s.Stats(); st.Tests != 2 || st.Failed != 0 || st.LastCode != codeDone || st.Running {
		t.Errorf("stats %+v", st)
	}
}

// checkServerResults: three streams with times inside the 2 s test, CPU valid, and no more
// bytes counted than the client moved.
func checkServerResults(t *testing.T, m client.Measurement) {
	t.Helper()
	if len(m.Server.Streams) != 3 || !m.Server.CPUValid {
		t.Fatalf("reverse=%v: server results %+v", m.Reverse, m.Server)
	}
	var got uint64
	for _, st := range m.Server.Streams {
		got += st.Bytes
		if !st.HasTimes || st.EndTime < 1.5 || st.EndTime > 3 {
			t.Errorf("reverse=%v: stream %+v", m.Reverse, st)
		}
	}
	moved := m.Sent
	if m.Reverse {
		moved = m.Received
	}
	if got == 0 || got > moved {
		t.Errorf("reverse=%v: server counted %d of %d bytes", m.Reverse, got, moved)
	}
}

// G3C-02: the upstream iperf3 client (3.16) ends both directions without an error and reads
// the server's results (the "-J" output carries the server's per-stream bytes).
func TestUpstreamClient(t *testing.T) {
	if _, err := os.Stat(upstream); err != nil {
		tier.NotRun(t, tier.TierUnit, "-", tier.ReasonHostToolMissing, upstream+" not installed (the interop partner)")
		return
	}
	s, addr := serve(t, loopbackOnly)
	host, port, _ := net.SplitHostPort(addr)
	for _, args := range [][]string{{"-P", "2"}, {"-P", "2", "-R"}, {"-O", "1"}} {
		waitIdle(t, s)
		cmd := exec.Command(upstream, append([]string{"-c", host, "-p", port, "-t", "2", "-J"}, args...)...) // #nosec G204 -- a fixed test program
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		var j struct {
			Error string `json:"error"`
			End   struct {
				SumReceived struct {
					Bytes float64 `json:"bytes"`
				} `json:"sum_received"`
			} `json:"end"`
		}
		if json.Unmarshal(out, &j) != nil || j.Error != "" || j.End.SumReceived.Bytes <= 0 {
			t.Fatalf("%v: %s", args, out)
		}
	}
}

// G3C-03: a second client while a test runs gets ACCESS_DENIED at once (upstream's "busy").
func TestBusy(t *testing.T) {
	s, addr := serve(t, loopbackOnly)
	first, _ := net.Dial("tcp", addr)
	defer func() { _ = first.Close() }()
	ck := cookie(t)
	_, _ = first.Write(ck[:])
	if st, err := proto.ReadState(first); err != nil || st != proto.ParamExchange {
		t.Fatalf("first: %v %v", st, err)
	}
	second, _ := net.Dial("tcp", addr)
	defer func() { _ = second.Close() }()
	ck2 := cookie(t)
	_, _ = second.Write(ck2[:])
	_ = second.SetDeadline(time.Now().Add(5 * time.Second))
	if st, err := proto.ReadState(second); err != nil || st != proto.AccessDenied {
		t.Fatalf("second: %v %v", st, err)
	}
	if s.Stats().Busy != 1 || !s.Stats().Running {
		t.Errorf("stats %+v", s.Stats())
	}
}

// G3C-04: parameters the server does not run are refused with SERVER_ERROR and the number.
func TestRefusedParams(t *testing.T) {
	s, addr := serve(t, loopbackOnly)
	for _, tc := range []struct {
		body string
		want int32
	}{
		{`{"udp":true,"time":2,"parallel":1,"omit":0}`, errUnimp},
		{`{"tcp":true,"time":200,"parallel":1,"omit":0}`, errMaxTest},
		{`{"tcp":true,"time":2,"parallel":64,"omit":0}`, errNumStreams},
		{`{"tcp":true,"time":2,"parallel":1,"bidirectional":true}`, errUnimp},
	} {
		c, _ := net.Dial("tcp", addr)
		ck := cookie(t)
		_, _ = c.Write(ck[:])
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		if st, err := proto.ReadState(c); err != nil || st != proto.ParamExchange {
			t.Fatal(st, err)
		}
		_ = proto.WriteFrame(c, []byte(tc.body))
		st, err := proto.ReadState(c)
		rep, _ := proto.ReadServerError(c)
		if err != nil || st != proto.ServerError || rep.Number != tc.want || !rep.ErrnoKnown {
			t.Errorf("%s: %v %v %+v", tc.body, st, err, rep)
		}
		_ = c.Close()
		waitIdle(t, s)
	}
	if st := s.Stats(); st.LastCode != codeParams || st.Failed != 4 {
		t.Errorf("stats %+v", st)
	}
}

// G3C-05: a peer outside the owner's networks is closed before anything is read or sent.
func TestPeerRefused(t *testing.T) {
	s, addr := serve(t, func(netip.Addr) bool { return false })
	c, _ := net.Dial("tcp", addr)
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := proto.ReadState(c); err == nil {
		t.Fatal("a refused peer got a state byte")
	}
	if s.Stats().Refused != 1 {
		t.Errorf("stats %+v", s.Stats())
	}
}

// G3C-06: streams that never come end the test after the bound; the server is free again.
func TestStreamsMissing(t *testing.T) {
	if testing.Short() {
		t.Skip("waits for the 10 s stream bound")
	}
	s, addr := serve(t, loopbackOnly)
	c, _ := net.Dial("tcp", addr)
	defer func() { _ = c.Close() }()
	ck := cookie(t)
	_, _ = c.Write(ck[:])
	_, _ = proto.ReadState(c)
	_ = proto.WriteFrame(c, []byte(`{"tcp":true,"time":1,"parallel":2,"omit":0,"client_version":"x"}`))
	_, _ = proto.ReadState(c) // CREATE_STREAMS; none is opened
	waitIdle(t, s)
	if st := s.Stats(); st.LastCode != codeStreams {
		t.Errorf("stats %+v", st)
	}
	if _, err := runClient(t, addr, false, 1); err != nil {
		t.Errorf("the server stayed busy: %v", err)
	}
}

func cookie(t *testing.T) proto.Cookie {
	t.Helper()
	ck, err := proto.NewCookie(random)
	if err != nil {
		t.Fatal(err)
	}
	return ck
}

func waitIdle(t *testing.T, s *Server) {
	t.Helper()
	for range 300 {
		if !s.Stats().Running {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the test never ended")
}

// G3C-07: LAN-only: loopback and private or link-local addresses on one of the box's own
// networks pass; public addresses (even on-link), routed private ones and odd forms do not.
func TestLANPeer(t *testing.T) {
	local := []netip.Prefix{netip.MustParsePrefix("192.168.8.199/24"), netip.MustParsePrefix("203.0.113.7/24"),
		netip.MustParsePrefix("fd00:1::5/64"), netip.MustParsePrefix("fe80::1/64")}
	for a, want := range map[string]bool{
		"127.0.0.1": true, "::1": true, "192.168.8.20": true, "::ffff:192.168.8.20": true, "fd00:1::9": true,
		"fe80::9%eth0": true, "192.168.9.20": false, "10.0.0.1": false, "203.0.113.9": false, "8.8.8.8": false,
		"fd00:2::9": false, "0.0.0.0": false, "224.0.0.1": false, "100.64.0.1": false,
	} {
		if got := LANPeer(netip.MustParseAddr(a), local); got != want {
			t.Errorf("%s: %v", a, got)
		}
	}
	if LANPeer(netip.MustParseAddr("192.168.8.20"), nil) {
		t.Error("no known network admits a LAN address")
	}
}

// G3C-08: the parameter checks, one per rule.
func TestParsePlan(t *testing.T) {
	ok := `{"tcp":true,"omit":1,"time":10,"parallel":4,"reverse":true,"len":131072,"client_version":"3.16","window":0,"MSS":0}`
	if p, n := ParsePlan([]byte(ok)); n != 0 || p.Streams != 4 || !p.Reverse || p.Seconds != 10 || p.Omit != 1 {
		t.Fatalf("%+v %d", p, n)
	}
	for body, want := range map[string]int32{
		`{"tcp":true,"time":0,"parallel":1}`:                 errDuration,
		`{"tcp":true,"time":1,"parallel":1,"omit":-1}`:       errOmit,
		`{"tcp":true,"time":100,"parallel":1,"omit":21}`:     errMaxTest,
		`{"tcp":true,"time":1,"parallel":0}`:                 errNumStreams,
		`{"tcp":true,"time":1,"parallel":1,"len":2000000}`:   errBlockSize,
		`{"tcp":true,"time":1,"parallel":1,"num":1000}`:      errUnimp,
		`{"tcp":true,"time":1,"parallel":1,"authtoken":"x"}`: errUnimp,
		`{"sctp":true,"time":1,"parallel":1}`:                errUnimp,
		`{"tcp":true,"tcp":true,"time":1,"parallel":1}`:      errUnimp,
		`[1]`:                                 errUnimp,
		`{"tcp":"yes","time":1,"parallel":1}`: errUnimp,
		`{"tcp":true,"time":1,"parallel":1,"x":` + deep(40) + `}`: errUnimp,
	} {
		if _, n := ParsePlan([]byte(body)); n != want {
			t.Errorf("%s: %d, want %d", body, n, want)
		}
	}
}

func deep(n int) string {
	s := "1"
	for range n {
		s = "[" + s + "]"
	}
	return s
}

// FuzzParsePlan: any parameter object either is refused or gives a plan inside the limits.
func FuzzParsePlan(f *testing.F) {
	f.Add([]byte(`{"tcp":true,"omit":0,"time":10,"parallel":4}`))
	f.Add([]byte(`{"tcp":true,"time":` + strconv.Itoa(MaxSeconds) + `,"parallel":16,"reverse":true}`))
	f.Add([]byte(`{"udp":true}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		p, n := ParsePlan(b)
		if n != 0 {
			return
		}
		if p.Seconds < 1 || p.Omit < 0 || p.Seconds+p.Omit > MaxSeconds || p.Streams < 1 || p.Streams > MaxStreams {
			t.Fatalf("accepted %+v from %q", p, b)
		}
	})
}
