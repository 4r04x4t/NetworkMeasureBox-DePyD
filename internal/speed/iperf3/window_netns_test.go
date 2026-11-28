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

// envWindowMatrix runs the whole measurement matrix of FIX-rcvbuf (slow: about a minute).
const envWindowMatrix = "NMB_IPERF3_WINDOW_MATRIX"

// windowCase is one download in a bed with 150 ms RTT and a 45 Mbit/s line.
type windowCase struct {
	name    string
	rmemMax int // net.ipv4.tcp_rmem max of the bed (the autotuning ceiling)
	budget  int // Limits.RecvMemBudget
	streams int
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
//     2 x 64 KiB / 150 ms, as on the router, and nothing flags it (autotuned: absent);
//   - a fixed buffer from the router's 1 MiB budget lifts that cap past the ceiling, a too small
//     fixed buffer is flagged window_limited.
func TestWindowAtLongRTT(t *testing.T) {
	tier.Need(t, tier.Netns)
	netns.Run(t, func(b *netns.Bed) {
		t := b.T()
		for _, p := range []string{iperf3Path, tcPath} {
			if _, err := os.Stat(p); err != nil {
				tier.NotRun(t, tier.TierNetns, "-", tier.ReasonProfileMissing, p+" not installed")
				return
			}
		}
		if r := b.Main().Exec(tcPath, "qdisc", "add", "dev", "lo", "root", "netem", "delay", "75ms", "rate", "45mbit", "limit", "10000"); r.Err != nil {
			tier.NotRun(t, tier.TierNetns, "-", tier.ReasonProfileMissing, "netem refused: "+string(r.Output))
			return
		}
		ip := &interop{b: b, t: t, clk: clock.New(nil, nil), port: 20000 + rand.IntN(40000)} // #nosec G404 -- a test port, not a secret
		cases := []windowCase{
			{"old-router-pc-kernel", 6 << 20, 0, 2},
			{"old-router-small-kernel", 128 << 10, 0, 2},
			{"router-limits-small-kernel", 128 << 10, RouterLimits().RecvMemBudget, 2},
			{"fixed-128k-flagged", 6 << 20, 128 << 10, 2},
		}
		if os.Getenv(envWindowMatrix) != "" {
			cases = append(cases, windowCase{"fixed-512k-small-kernel", 128 << 10, 512 << 10, 2},
				windowCase{"fixed-512k-4-streams", 128 << 10, 512 << 10, 4},
				windowCase{"old-router-4-streams-small-kernel", 128 << 10, 0, 4},
				windowCase{"fixed-256k-small-kernel", 128 << 10, 256 << 10, 2})
		}
		got := map[string]windowGot{}
		for _, c := range cases {
			got[c.name] = ip.windowRun(c)
		}
		checkWindow(t, got)
	})
}

func (ip *interop) windowRun(c windowCase) windowGot {
	rmem := "4096 87380 " + strconv.Itoa(c.rmemMax)
	if err := os.WriteFile("/proc/sys/net/ipv4/tcp_rmem", []byte(rmem), 0); err != nil {
		ip.t.Fatalf("tcp_rmem: %v", err)
	}
	lim := RouterLimits()
	lim.RecvMemBudget = c.budget
	e, err := New(Deps{Random: kernrand.Read, Version: testIdentity}, lim)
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
	ip.t.Logf("%-34s rmem_max %7d budget %7d streams %d: %6.2f Mbit/s kernel %v rtt %v bound %s limited %v",
		c.name, c.rmemMax, c.budget, c.streams, g.rate/1e6, g.kernel, deref(tr.RecvRTTMs), mbps(g.bound), deref(g.limited))
	return g
}

func checkWindow(t testing.TB, got map[string]windowGot) {
	pc, small := got["old-router-pc-kernel"], got["old-router-small-kernel"]
	fixed, flagged := got["router-limits-small-kernel"], got["fixed-128k-flagged"]
	if pc.rate < 25e6 {
		t.Errorf("the 32 KiB read buffer capped the rate at %.1f Mbit/s (the kernel window should)", pc.rate/1e6)
	}
	if small.rate > 12e6 || small.limited != nil {
		t.Errorf("small autotuning ceiling: %.1f Mbit/s limited %v (want the window cap, flag absent)", small.rate/1e6, small.limited)
	}
	if fixed.rate < 1.5*small.rate {
		t.Errorf("the router budget gave %.1f Mbit/s, not above the autotuned %.1f", fixed.rate/1e6, small.rate/1e6)
	}
	if flagged.limited == nil || !*flagged.limited {
		t.Errorf("a 128 KiB budget at 150 ms was not flagged: %.1f Mbit/s bound %s", flagged.rate/1e6, mbps(flagged.bound))
	}
}

func deref[T any](p *T) any {
	if p == nil {
		return "-"
	}
	return *p
}
