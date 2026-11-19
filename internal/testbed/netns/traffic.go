package netns

import (
	"testing"

	"nmb/internal/testbed/nl"
)

// Watch holds the counters of some cables at one moment, so a test can say which cable the
// traffic took afterwards (REQ-TS-0177, REQ-CT-0014; 5.4.5).
type Watch struct {
	b    *Bed
	base map[*Cable][2]nl.Stats
}

// Watch reads the counters of both ends of every cable now.
func (b *Bed) Watch(cables ...*Cable) *Watch {
	b.t.Helper()
	w := &Watch{b: b, base: map[*Cable][2]nl.Stats{}}
	for _, c := range cables {
		w.base[c] = [2]nl.Stats{b.Counters(c.A, c.IfA), b.Counters(c.Z, c.IfZ)}
	}
	return w
}

// Traffic is what crossed a cable since the watch began, counted at each end.
type Traffic struct {
	ABytes, ZBytes     uint64 // received plus sent at the A end and at the Z end
	APackets, ZPackets uint64
}

// Bytes is the larger count of the two ends.
func (tr Traffic) Bytes() uint64 { return max(tr.ABytes, tr.ZBytes) }

// Traffic reads a watched cable's counters again and returns the difference.
func (w *Watch) Traffic(c *Cable) Traffic {
	w.b.t.Helper()
	base, ok := w.base[c]
	if !ok {
		w.b.t.Fatalf("netns: cable %v is not watched", c)
		return Traffic{}
	}
	a, z := w.b.Counters(c.A, c.IfA), w.b.Counters(c.Z, c.IfZ)
	return Traffic{
		ABytes:   a.RxBytes + a.TxBytes - base[0].RxBytes - base[0].TxBytes,
		ZBytes:   z.RxBytes + z.TxBytes - base[1].RxBytes - base[1].TxBytes,
		APackets: a.RxPackets + a.TxPackets - base[0].RxPackets - base[0].TxPackets,
		ZPackets: z.RxPackets + z.TxPackets - base[1].RxPackets - base[1].TxPackets,
	}
}

// AssertTrafficOn fails t unless at least minBytes crossed the cable since the watch began.
func AssertTrafficOn(t testing.TB, w *Watch, c *Cable, minBytes uint64) {
	t.Helper()
	if tr := w.Traffic(c); tr.Bytes() < minBytes {
		t.Errorf("netns: cable %v carried %d bytes, want at least %d", c, tr.Bytes(), minBytes)
	}
}

// AssertNoTrafficOn fails t when anything crossed the cable since the watch began. Every frame
// counts; the nodes make no IPv6 link-local addresses, so a quiet cable stays at zero.
func AssertNoTrafficOn(t testing.TB, w *Watch, c *Cable) {
	t.Helper()
	if tr := w.Traffic(c); tr.ABytes != 0 || tr.ZBytes != 0 {
		t.Errorf("netns: cable %v carried %d/%d bytes (%d/%d packets), want none", c, tr.ABytes, tr.ZBytes, tr.APackets, tr.ZPackets)
	}
}
