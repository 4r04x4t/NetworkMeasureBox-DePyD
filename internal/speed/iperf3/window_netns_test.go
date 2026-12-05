package iperf3

import (
	"context"
	"encoding/json"
	"math/rand/v2"
	"os"
	"strconv"
	"testing"

	"nmb/internal/clock"
	"nmb/internal/speed"
	"nmb/internal/statefile/kernrand"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/tier"
)

// tcPath is the system's tc (iproute2), used only inside the bed to add a netem delay.
const tcPath = "/usr/sbin/tc"

// bedTCPRmem is tcp_rmem of the bed's private network namespace (never the PC's).
const bedTCPRmem = "/proc/sys/net/ipv4/tcp_rmem"

// envWindowMatrix runs the whole measurement matrix of FIX-rcvbuf (slow: about a minute).
const envWindowMatrix = "NMB_IPERF3_WINDOW_MATRIX"

// windowCase is one download in a bed with 150 ms RTT and a line of rate (45mbit unless set).
type windowCase struct {
	name    string
	rmemMax int // net.ipv4.tcp_rmem max of the bed (the autotuning ceiling)
	budget  int // Limits.RecvMemBudget
	streams int
	rate    string // netem rate of the line; "" is 45mbit
}

// netemLine (re)sets the bed's loopback to 75 ms each way (150 ms RTT) at rate, with a queue
// of 10000 packets (large enough that a big window fills it and inflates the RTT).
func netemLine(b *netns.Bed, verb, rate string) netns.ChildResult {
	return b.Main().Exec(tcPath, "qdisc", verb, "dev", "lo", "root", "netem", "delay", "75ms", "rate", rate, "limit", "10000")
}

type windowGot struct {
	rate    float64
	limited *bool
	bound   *float64
	kernel  []int
}

// TestWindowAtLongRTT (FIX-rcvbuf, REQ-RM-0069 vector iperf3-recv-window): the real upstream
// server behind 150 ms of netem delay and a 45 Mbit/s rate on the bed's loopback, the router's
// limits. It proves the device-test-10 cause and the fix:
//   - the 32 KiB read buffer does not cap the rate (the kernel window does): with the PC's
//     autotuning ceiling the old router limits reach the line;
//   - an autotuning ceiling of 128 KiB (what a 32 MiB box's kernel sets) caps 2 streams near
//     2 x 64 KiB / 150 ms, as on the router;
//   - a fixed 1 MiB budget or the router's raised 512 KiB autotuning ceiling lifts that cap,
//     a too small fixed buffer or ceiling is flagged window_limited;
//   - a 10 Mbit/s line behind a large buffer (the queue fills, the receiver RTT inflates) is
//     line-limited and not flagged (round 2: the bound divides by the min RTT).
func TestWindowAtLongRTT(t *testing.T) {
	tier.Need(t, tier.Netns)
	netns.Run(t, func(b *netns.Bed) {
		t := b.T()
		for _, p := range []string{iperf3Path, tcPath} {
			if _, err := os.Stat(p); err != nil {
				tier.NotRun(t, tier.TierNetns, "-", tier.ReasonHostToolMissing, p+" not installed")
				return
			}
		}
		if r := netemLine(b, "add", "45mbit"); r.Err != nil {
			tier.NotRun(t, tier.TierNetns, "-", tier.ReasonProfileMissing, "netem refused: "+string(r.Output))
			return
		}
		ip := &interop{b: b, t: t, clk: clock.New(nil, nil), port: 20000 + rand.IntN(40000)} // #nosec G404 -- a test port, not a secret
		cases := []windowCase{
			{"old-router-pc-kernel", 6 << 20, 0, 2, ""},
			{"old-router-small-kernel", 128 << 10, 0, 2, ""},
			{"fixed-1m-small-kernel", 128 << 10, 1 << 20, 2, ""},
			{"fixed-128k-flagged", 6 << 20, 128 << 10, 2, ""},
			{"router-raised-ceiling", 512 << 10, 0, 2, ""},
			// round 2: a slow line behind a large fixed buffer fills the queue (RTT inflated
			// toward 750 ms): line-limited, so false
			{"line-limited-large-buffer", 6 << 20, 2 << 20, 1, "10mbit"},
			{"line-limited-router", 512 << 10, 0, 2, "10mbit"},
		}
		if os.Getenv(envWindowMatrix) != "" {
			cases = append(cases, windowCase{"fixed-512k-small-kernel", 128 << 10, 512 << 10, 2, ""},
				windowCase{"fixed-512k-4-streams", 128 << 10, 512 << 10, 4, ""},
				windowCase{"old-router-4-streams-small-kernel", 128 << 10, 0, 4, ""},
				windowCase{"router-4-streams-raised-ceiling", 512 << 10, 0, 4, ""},
				windowCase{"fixed-256k-small-kernel", 128 << 10, 256 << 10, 2, ""})
		}
		got := map[string]windowGot{}
		for _, c := range cases {
			rate := c.rate
			if rate == "" {
				rate = "45mbit"
			}
			if r := netemLine(b, "change", rate); r.Err != nil {
				t.Fatalf("netem %s: %v %s", rate, r.Err, r.Output)
			}
			got[c.name] = ip.windowRun(c)
		}
		checkWindow(t, got)
	})
}

func (ip *interop) windowRun(c windowCase) windowGot {
	rmem := "4096 87380 " + strconv.Itoa(c.rmemMax)
	if err := os.WriteFile(bedTCPRmem, []byte(rmem), 0); err != nil {
		ip.t.Fatalf("tcp_rmem: %v", err)
	}
	lim := RouterLimits()
	lim.RecvMemBudget = c.budget
	ceiling := func() (int, bool) {
		b, err := os.ReadFile(bedTCPRmem) // the bed's own namespace
		if err != nil {
			return 0, false
		}
		return ParseTCPRmem(b)
	}
	e, err := New(Deps{Random: kernrand.Read, Version: testIdentity, RecvCeiling: ceiling}, lim)
	if err != nil {
		ip.t.Fatalf("New: %v", err)
	}
	ip.serve(1)
	req := ip.request(speed.DirectionDown, c.streams, 5)
	var res speed.Result
	for range 50 {
		if res, err = e.Run(context.Background(), req); err != nil || res.Reason != speed.ReasonServerUnreachable {
			break
		}
		_ = ip.clk.Sleep(context.Background(), 100e6)
	}
	ip.wg.Wait()
	if err != nil || res.DownBps == nil {
		ip.t.Fatalf("%s: %v reason %q %s", c.name, err, res.Reason, res.RawJSON)
	}
	var rec struct {
		Tries []tryRecord `json:"tries"`
	}
	if err := json.Unmarshal(res.RawJSON, &rec); err != nil || len(rec.Tries) != 1 {
		ip.t.Fatalf("%s: record %v %s", c.name, err, res.RawJSON)
	}
	tr := rec.Tries[0]
	g := windowGot{rate: *res.DownBps, limited: tr.WindowLimited, bound: tr.WindowBound, kernel: tr.RecvBufKernel}
	ip.t.Logf("%-34s line %-6s rmem_max %7d budget %7d streams %d: %6.2f Mbit/s kernel %v rtt %v min %v bound %s limited %v",
		c.name, c.rate, c.rmemMax, c.budget, c.streams, g.rate/1e6, g.kernel, deref(tr.RecvRTTMs), deref(tr.RecvMinRTTMs), mbps(g.bound), deref(g.limited))
	return g
}

func checkWindow(t testing.TB, got map[string]windowGot) {
	pc, small := got["old-router-pc-kernel"], got["old-router-small-kernel"]
	fixed := got["fixed-1m-small-kernel"]
	if pc.rate < 25e6 {
		t.Errorf("the 32 KiB read buffer capped the rate at %.1f Mbit/s (the kernel window should)", pc.rate/1e6)
	}
	if small.rate > 12e6 {
		t.Errorf("small autotuning ceiling: %.1f Mbit/s (want the window cap)", small.rate/1e6)
	}
	if fixed.rate < 1.5*small.rate {
		t.Errorf("a 1 MiB budget gave %.1f Mbit/s, not above the autotuned %.1f", fixed.rate/1e6, small.rate/1e6)
	}
	for _, name := range []string{"fixed-128k-flagged", "old-router-small-kernel"} {
		if g := got[name]; g.limited == nil || !*g.limited {
			t.Errorf("%s: window-limited at 150 ms not flagged: %.1f Mbit/s bound %s limited %v", name, g.rate/1e6, mbps(g.bound), deref(g.limited))
		}
	}
	if r := got["router-raised-ceiling"]; r.rate < 1.5*small.rate {
		t.Errorf("the raised 512 KiB ceiling gave %.1f Mbit/s, not above the stock-like %.1f", r.rate/1e6, small.rate/1e6)
	}
	for _, name := range []string{"line-limited-large-buffer", "line-limited-router"} {
		g := got[name]
		if g.rate < 7e6 || g.limited == nil || *g.limited {
			t.Errorf("%s: line-limited %.2f Mbit/s flagged %v (bound %s), want false", name, g.rate/1e6, deref(g.limited), mbps(g.bound))
		}
	}
}

func deref[T any](p *T) any {
	if p == nil {
		return "-"
	}
	return *p
}
