package minute

import (
	"math/rand/v2"
	"net/netip"
	"slices"
	"strings"
	"testing"
)

// twoPass is the reference of the minute formulas, written apart from Summarize: the answered
// round trips in send order, then each figure on its own.
func twoPass(rtts []uint32) Summary {
	var s Summary
	var ok []uint32
	for _, v := range rtts {
		s.Sent++
		if v == Lost {
			s.Lost++
			continue
		}
		ok = append(ok, v)
	}
	if len(ok) == 0 {
		return s
	}
	s.HasRTT = true
	var sum uint64
	for _, v := range ok {
		sum += uint64(v)
	}
	s.Avg = uint32(sum / uint64(len(ok))) // #nosec G115 -- the mean of uint32 values
	if len(ok) >= 2 {
		var d uint64
		for i := 1; i < len(ok); i++ {
			d += uint64(diff(ok[i], ok[i-1]))
		}
		s.HasJitter, s.Jitter = true, uint32(d/uint64(len(ok)-1)) // #nosec G115 -- a count of a test vector; the mean of uint32 differences
	}
	sorted := slices.Clone(ok)
	slices.Sort(sorted)
	s.Min, s.Max = sorted[0], sorted[len(sorted)-1]
	// nearest rank: the smallest value with at least 95 % of the values at or below it
	rank := (95*len(sorted) + 99) / 100
	s.P95 = sorted[rank-1]
	return s
}

func summarize(rtts []uint32) Summary {
	a := NewAcc(len(rtts))
	a.Reset(29381040)
	for _, v := range rtts {
		a.Answer(a.Add(), v)
	}
	var j Jitter3550
	return a.Summarize(0, &j, make([]uint32, len(rtts)))
}

func sameFigures(a, b Summary) bool {
	return a.Sent == b.Sent && a.Lost == b.Lost && a.HasRTT == b.HasRTT && a.Min == b.Min && a.Avg == b.Avg &&
		a.Max == b.Max && a.P95 == b.P95 && a.HasJitter == b.HasJitter && a.Jitter == b.Jitter
}

// T-M01-03 (REQ-RM-0018, REQ-PP-0032), T-M01-14 (REQ-RE-0070): the minute statistics equal the
// two-pass computation on random and adversarial vectors: equal values, one value, all lost,
// 6,000 values, values near 2^31 µs.
func TestSummaryEqualsTwoPass(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2)) // #nosec G404 -- a fixed-seed generator makes the same vectors every run; nothing secret
	cases := map[string][]uint32{
		"one":       {12345},
		"all-lost":  {Lost, Lost, Lost},
		"equal":     {500, 500, 500, 500},
		"near-2^31": {1<<31 - 1, 1 << 31, 1<<31 + 7, Lost, 1<<31 - 3},
		"twenty":    {1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20},
	}
	for _, n := range []int{2, 19, 120, 121, 6000} {
		v := make([]uint32, n)
		for i := range v {
			if r.IntN(10) == 0 {
				continue
			}
			v[i] = 1 + r.Uint32N(200000)
		}
		cases["random"+strings.Repeat("+", n%7)+string(rune('a'+n%26))] = v
	}
	for name, v := range cases {
		got, want := summarize(v), twoPass(v)
		if !sameFigures(got, want) {
			t.Errorf("%s: %+v, want %+v", name, got, want)
		}
	}
	if s := summarize(cases["twenty"]); s.P95 != 19 {
		t.Errorf("p95 of 1..20 by nearest rank: %d, want 19 (O-F04-031)", s.P95)
	}
}

// T-M01-12 (REQ-CL-0152): a minute with only lost samples has no round trip and no jitter,
// never a 0; one answer gives figures but no jitter.
func TestUnmeasuredIsAbsent(t *testing.T) {
	s := summarize([]uint32{Lost, Lost})
	if s.Sent != 2 || s.Lost != 2 || s.HasRTT || s.HasJitter || s.HasRFC3550 {
		t.Fatalf("%+v", s)
	}
	s = summarize([]uint32{Lost, 900})
	if !s.HasRTT || s.Min != 900 || s.HasJitter || s.HasRFC3550 {
		t.Fatalf("%+v", s)
	}
}

// T-M01-14: the RFC 3550 estimator follows appendix A.8 (J += |D| - ((J + 8) >> 4) in 1/16
// units) and stays within 1 µs of the real-valued recursion J += (|D| - J)/16 of 6.4.1; it is
// carried over the minute's edge.
func TestRFC3550Estimator(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4)) // #nosec G404 -- a fixed-seed generator makes the same vectors every run; nothing secret
	var j Jitter3550
	var ref float64
	prev := uint32(0)
	for i := 0; i < 5000; i++ {
		v := 10000 + r.Uint32N(5000)
		j.Next(v)
		if i > 0 {
			d := float64(v) - float64(prev)
			if d < 0 {
				d = -d
			}
			ref += (d - ref) / 16
		}
		prev = v
		got, ok := j.Value()
		if i > 0 && (!ok || float64(got) < ref-1.5 || float64(got) > ref+1.5) {
			t.Fatalf("step %d: %d, reference %.2f", i, got, ref)
		}
	}
	// over a minute's edge: the second minute's first difference is to the first minute's last
	a, b := NewAcc(4), NewAcc(4)
	a.Reset(1)
	b.Reset(2)
	a.Answer(a.Add(), 1000)
	b.Answer(b.Add(), 1160)
	var e Jitter3550
	sa := a.Summarize(0, &e, make([]uint32, 4))
	sb := b.Summarize(0, &e, make([]uint32, 4))
	if sa.HasRFC3550 || !sb.HasRFC3550 || sb.RFC3550 != 10 {
		t.Fatalf("across the edge: %+v then %+v (want 160/16 = 10)", sa, sb)
	}
}

// T-M01-03: no allocation per sample or per summary in the steady state.
func TestAccumulatorAllocatesNothing(t *testing.T) {
	a := NewAcc(130)
	scratch := make([]uint32, 130)
	var j Jitter3550
	minute := int64(0)
	n := testing.AllocsPerRun(50, func() {
		minute++
		a.Reset(minute)
		for i := 0; i < 120; i++ {
			a.Answer(a.Add(), uint32(1000+i%7))
		}
		_ = a.Summarize(0, &j, scratch)
	})
	if n != 0 {
		t.Fatalf("%v allocations per minute", n)
	}
	a.Reset(1)
	for i := 0; i < 130; i++ {
		a.Add()
	}
	if a.Add() != -1 || a.Dropped != 1 {
		t.Fatalf("a full buffer took a sample: dropped %d", a.Dropped)
	}
}

// The file format: every summary survives a line and back; absent figures are "-".
func TestLineRoundTrip(t *testing.T) {
	addr := netip.MustParseAddr("192.0.2.1")
	for _, v := range [][]uint32{{Lost}, {7}, {7, 9, Lost, 4000000000}} {
		s := summarize(v)
		line := string(AppendLine(nil, s, addr))
		if !strings.HasSuffix(line, "\n") || len(line) > LineMax {
			t.Fatalf("line %q", line)
		}
		got, a, err := ParseLine(strings.TrimSuffix(line, "\n"))
		if err != nil || a != addr || !sameFigures(got, s) || got.Minute != s.Minute || got.HasRFC3550 != s.HasRFC3550 ||
			got.LostTimeout != s.LostTimeout || got.LostUnsendable != s.LostUnsendable {
			t.Fatalf("%q: %+v %v %v; want %+v", line, got, a, err, s)
		}
	}
	if got := string(AppendLine(nil, summarize([]uint32{Lost, Lost}), addr)); got != "1762862400 192.0.2.1 2 2 2 0 0 0 - - - - - -\n" {
		t.Fatalf("all lost: %q", got)
	}
	for _, bad := range []string{"", "1 192.0.2.1 1 1 1 0 0 0 - - - - - -", "60 192.0.2.1 1 2 2 0 0 0 - - - - - -",
		"60 192.0.2.1 1 0 0 0 0 0 5 - - - - -", "60 x 1 1 1 0 0 0 - - - - - -", "60 192.0.2.1 - 0 0 0 0 0 - - - - - -",
		"60 192.0.2.1 01 1 1 0 0 0 - - - - - -", "60 192.0.2.1 2 2 1 0 0 0 - - - - - -", "60 192.0.2.1 1 0 0 0 0 0 - - - - - -",
		"60 192.0.2.1 1 1 1 0 0 0 5 5 5 5 - -", "60 0.0.0.0 1 1 1 0 0 0 - - - - - -", "60 :: 1 1 1 0 0 0 - - - - - -",
		"60 0:: 1 1 1 0 0 0 - - - - - -", "0 0:: 0 0 0 0 0 0 0 0", "60 192.0.2.1 1 1 - - - - - -"} {
		if _, _, err := ParseLine(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// FuzzMinuteLine: a line that parses is printed back to the same text.
func FuzzMinuteLine(f *testing.F) {
	f.Add("1762862400 192.0.2.1 120 1 1 0 0 0 8000 9000 15000 11000 230 410")
	f.Add("60 2001:db8::1 2 2 0 2 0 0 - - - - - -")
	f.Add("60 192.0.2.1 120 120 0 120 0 0 - - - - - -")
	f.Fuzz(func(t *testing.T, line string) {
		s, a, err := ParseLine(line)
		if err != nil {
			return
		}
		if got := string(AppendLine(nil, s, a)); got != line+"\n" {
			t.Fatalf("%q printed as %q", line, got)
		}
	})
}

// M-01 round 3: a request the network refused to send is a lost sample (KF-0025), counted
// apart as lost_unsendable; a local send failure and a request whose socket ended are not
// measured; a full buffer drops; every count reaches the line and back.
func TestOutcomeCounts(t *testing.T) {
	a := NewAcc(5)
	a.Reset(29381040)
	a.AddUnsendable()
	a.AddUnsendable()
	a.NotSent()
	a.Answer(a.Add(), 700)
	lost := a.Add()
	void := a.Add()
	a.Void(void)
	a.Answer(void, 900) // a reply for a voided request changes nothing
	if a.Add() != -1 || !a.Full() {
		t.Fatal("a sixth request fitted in five")
	}
	_ = lost
	var j Jitter3550
	s := a.Summarize(0, &j, make([]uint32, 5))
	want := Summary{Minute: 29381040, Sent: 4, Lost: 3, LostTimeout: 1, LostUnsendable: 2, NotMeasured: 2, Dropped: 1,
		HasRTT: true, Min: 700, Avg: 700, Max: 700, P95: 700}
	if s != want {
		t.Fatalf("%+v\nwant %+v", s, want)
	}
	line := string(AppendLine(nil, s, netip.MustParseAddr("192.0.2.1")))
	if line != "1762862400 192.0.2.1 4 3 1 2 2 1 700 700 700 700 - -\n" {
		t.Fatalf("line %q", line)
	}
	if got, _, err := ParseLine(strings.TrimSuffix(line, "\n")); err != nil || got != want {
		t.Fatalf("read back %+v %v", got, err)
	}
	a.Reset(29381041)
	if a.Unsendable+a.NotMeasured+a.Dropped != 0 || a.Full() {
		t.Fatal("Reset kept counts")
	}
}

// RFC 3550 A.8 to the bit: the estimate after a fixed sequence, the value computed by hand from
// J += |D| - ((J + 8) >> 4) in 1/16 units (the rounding term of the RFC's code decides the last
// digit: without it the result is 29, not 28).
func TestRFC3550ExactVector(t *testing.T) {
	const wantRFC3550 = 28
	var j Jitter3550
	for _, v := range []uint32{1000, 1100, 1105, 1300, 1290, 1291, 1600, 1601, 1602, 1603} {
		j.Next(v)
	}
	if got, ok := j.Value(); !ok || got != wantRFC3550 {
		t.Fatalf("J = %d, want %d", got, wantRFC3550)
	}
}
