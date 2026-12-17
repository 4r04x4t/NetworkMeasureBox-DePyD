//go:build !router

package cloudflare

import (
	"math/bits"
	"time"
)

// defaultRmemMax is the kernel's default tcp_rmem max (6 MiB) when it cannot be read.
const defaultRmemMax = 6 << 20

// EstimateBytes is the data one run may use at the given rates (brief 8): the two phases at
// the rates with 5 % overhead, the unread tails and in-flight bytes of every download
// connection that can be cut, and 1 MiB for handshakes, metadata and probes. Saturating.
func EstimateBytes(downBps, upBps, rmemMax uint64) uint64 {
	tails := sat(uint64(streams*(1+reconnectsPerStr)), rmemMax)
	return satAdd(satAdd(phaseBytes(downBps), phaseBytes(upBps)), satAdd(tails, 1<<20))
}

// phaseBytes is rate × 8 s × 1.05 / 8 bytes, saturating.
func phaseBytes(bps uint64) uint64 {
	secs := uint64(phaseLen / 1_000_000_000)
	hi, lo := bits.Mul64(bps, secs*105)
	if hi >= 800 {
		return ^uint64(0)
	}
	q, _ := bits.Div64(hi, lo, 800)
	return q
}

func sat(a, b uint64) uint64 {
	hi, lo := bits.Mul64(a, b)
	if hi != 0 {
		return ^uint64(0)
	}
	return lo
}

func satAdd(a, b uint64) uint64 {
	s, c := bits.Add64(a, b, 0)
	if c != 0 {
		return ^uint64(0)
	}
	return s
}

// uploadFits says whether the remaining budget holds the upload's estimate (brief 4.5): the
// upload rate is not known before it runs, so the measured download rate stands for it (an
// upper bound on most lines); unknown download rate: it fits (the running budget check stops
// the phase anyway).
func (r *run) uploadFits(down *dirResult) bool {
	b := r.req.Budget
	if b.Unlimited || down == nil || down.rate == nil {
		return true
	}
	u := r.usage()
	used := satAdd(satAdd(u.BytesDown, u.BytesUp), r.inflight.Load())
	need := satAdd(phaseBytes(*down.rate), 1<<20)
	return used < b.MaxBytes && b.MaxBytes-used >= need
}

// rmemMax is Deps.RmemMax or the kernel default.
func (r *run) rmemMax() uint64 {
	if f := r.e.d.RmemMax; f != nil {
		if v, ok := f(); ok {
			return v
		}
	}
	return defaultRmemMax
}

// RunBound is the run's own deadline, for the runner's bounds table (M-04 D9).
func RunBound() time.Duration { return runDeadline }

// Overshoot is what may still arrive after the engine stopped at its byte budget: the active
// streams' receive buffers, bounded per stream by defaultRmemMax so large sysctl tcp_rmem
// ceilings (e.g. 64 MiB from nmb-netd) do not lock out Cloudflare prematurely.
func Overshoot(rmemMax uint64) uint64 {
	if rmemMax == 0 || rmemMax > defaultRmemMax {
		rmemMax = defaultRmemMax
	}
	return sat(uint64(streams), rmemMax)
}
