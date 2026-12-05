package iperf3

import (
	"context"
	"math/rand/v2"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/speed"
	"nmb/internal/speed/iperf3/client"
	"nmb/internal/statefile/kernrand"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/tier"
)

// iperf3Path is the system's upstream iperf3, the interop partner of brief M-09 8.3 (test only,
// docs/DEPENDENCIES.md row of B12; Ubuntu 3.16 on the development PC).
const iperf3Path = "/usr/bin/iperf3"

// T-01, REQ-RM-0069, REQ-TS-0040: the native client against the real upstream server, in a bed
// of its own (loopback of a private network namespace, nothing leaves it): download, upload and
// both with 4 streams, a busy server, and the 3.16 form of the total rate limit (O-1: a close
// during the test, no refusal). Real time: the partner is a real program.
func TestInteropUpstreamServer(t *testing.T) {
	tier.Need(t, tier.Netns)
	netns.Run(t, func(b *netns.Bed) {
		t := b.T()
		if _, err := os.Stat(iperf3Path); err != nil {
			tier.NotRun(t, tier.TierNetns, "-", tier.ReasonHostToolMissing, iperf3Path+" not installed (the interop partner)")
			return
		}
		v := b.Main().Exec(iperf3Path, "--version")
		t.Logf("partner: %s", strings.SplitN(string(v.Output), "\n", 2)[0])
		ip := &interop{b: b, t: t, clk: clock.New(nil, nil), port: 20000 + rand.IntN(40000)} // #nosec G404 -- a test port, not a secret
		ip.directions()
		ip.busy()
		ip.rateLimit()
	})
}

// interop is one bed's partner server and the engine.
type interop struct {
	b    *netns.Bed
	t    testing.TB
	clk  clock.Clock
	port int
	wg   sync.WaitGroup
}

// serve starts "iperf3 -s -1" n times one after the other (one test each, ending by itself after
// 20 s without a client), with extra arguments.
func (ip *interop) serve(n int, extra ...string) {
	args := append([]string{"-s", "-1", "-B", "127.0.0.1", "-p", strconv.Itoa(ip.port), "--idle-timeout", "20"}, extra...)
	ip.wg.Add(1)
	go func() {
		defer ip.wg.Done()
		for range n {
			res := ip.b.Main().Exec(iperf3Path, args...)
			if res.Err != nil {
				ip.t.Errorf("iperf3 -s: %v (%s)", res.Err, res.Output)
			}
		}
	}()
}

func (ip *interop) engine() *Engine {
	e, err := New(Deps{Random: kernrand.Read, Version: testIdentity}, DefaultLimits())
	if err != nil {
		ip.t.Fatalf("New: %v", err)
	}
	return e
}

func (ip *interop) request(dir speed.Direction, streams int, secs int) speed.Request {
	return speed.Request{Dial: (&net.Dialer{}).DialContext, Clock: ip.clk, Trigger: speed.TriggerPerson,
		Budget: speed.Budget{Decided: true, Unlimited: true},
		Target: speed.Target{Host: "127.0.0.1", Port: uint16(ip.port)}, // #nosec G115 -- 20000..59999
		Plan:   speed.Plan{Protocol: speed.ProtocolTCP, Streams: streams, Duration: time.Duration(secs) * time.Second, Direction: dir}}
}

// run runs the engine, waiting for the partner to listen: a refused connect means it has not
// bound its port yet (no connection is made to a listener outside a test, N1).
func (ip *interop) run(ctx context.Context, req speed.Request) speed.Result {
	e := ip.engine()
	for range 50 {
		res, err := e.Run(ctx, req)
		if err != nil {
			ip.t.Fatalf("Run: %v", err)
		}
		if res.Reason != speed.ReasonServerUnreachable {
			return res
		}
		_ = ip.clk.Sleep(ctx, 100*time.Millisecond)
	}
	ip.t.Fatalf("the partner never listened on %d", ip.port)
	return speed.Result{}
}

func (ip *interop) directions() {
	for _, tc := range []struct {
		dir   speed.Direction
		tests int
	}{{speed.DirectionDown, 1}, {speed.DirectionUp, 1}, {speed.DirectionBoth, 2}} {
		ip.serve(tc.tests)
		res := ip.run(context.Background(), ip.request(tc.dir, 4, 3))
		ip.wg.Wait()
		if res.Reason != "" {
			ip.t.Errorf("%s: reason %q; %s", tc.dir, res.Reason, res.RawJSON)
			continue
		}
		ip.t.Logf("%s: down %s up %s retrans %s cpu %v of %v limited=%v bytes down %d up %d", tc.dir, mbps(res.DownBps),
			mbps(res.UpBps), int64s(res.Retrans), res.CPU.Time, res.CPU.Elapsed, res.CPU.Limited, res.Usage.BytesDown, res.Usage.BytesUp)
		if (tc.dir != speed.DirectionUp) != (res.DownBps != nil) || (tc.dir != speed.DirectionDown) != (res.UpBps != nil) {
			ip.t.Errorf("%s: down %v up %v", tc.dir, res.DownBps, res.UpBps)
		}
	}
}

// busy: a second client while the partner runs a test gets ACCESS_DENIED: server_busy.
func (ip *interop) busy() {
	ip.serve(1)
	first := make(chan speed.Result, 1)
	go func() { first <- ip.run(context.Background(), ip.request(speed.DirectionUp, 1, 4)) }()
	_ = ip.clk.Sleep(context.Background(), 1500*time.Millisecond)
	res, err := ip.engine().Run(context.Background(), ip.request(speed.DirectionDown, 1, 1))
	if err != nil || res.Reason != speed.ReasonServerBusy || res.Refused != nil {
		ip.t.Errorf("second client: %v reason %q refused %+v", err, res.Reason, res.Refused)
	}
	if r := <-first; r.Reason != "" {
		ip.t.Errorf("first client: reason %q", r.Reason)
	}
	ip.wg.Wait()
}

// rateLimit: a 3.16 server with --server-bitrate-limit ends a test above it by closing (it never
// sends 27 up to 3.20): control_closed after the parameters were taken, no values, no refusal.
func (ip *interop) rateLimit() {
	ip.serve(1, "--server-bitrate-limit", "1M/1") // averaged over 1 s (the default 5 s outlasts the test)
	res := ip.run(context.Background(), ip.request(speed.DirectionUp, 1, 3))
	ip.wg.Wait()
	ip.t.Logf("rate limit: reason %q phase %+v refused %+v", res.Reason, res.Up, res.Refused)
	if res.Reason != speed.ReasonControlClosed || res.Up.Phase != client.PhaseRunning || res.UpBps != nil || res.Refused != nil {
		ip.t.Errorf("reason %q up %v refused %+v; %s", res.Reason, res.UpBps, res.Refused, res.RawJSON)
	}
}

func mbps(v *float64) string {
	if v == nil {
		return "-"
	}
	return strconv.FormatFloat(*v/1e6, 'f', 1, 64) + " Mbit/s"
}

func int64s(v *int64) string {
	if v == nil {
		return "-"
	}
	return strconv.FormatInt(*v, 10)
}
