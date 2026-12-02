package figures

import (
	"math/bits"
	"slices"
	"sort"

	"nmb/internal/ownaction/spans"
	"nmb/internal/report/figures/dec"
)

// targetAcc is one target's sums; targets are kept sorted by id and found by binary search.
type targetAcc struct {
	Target
	used bool
	counts
	rtt sample
}

type bucketAcc struct {
	used bool
	counts
	rtt, jitter meanAcc
}

// pingAcc collects the minutes in one pass. Buckets and covered minutes are arrays indexed by
// time from the window's start (the window is at most MaxWindowMs long).
type pingAcc struct {
	targets        []targetAcc
	ids            []int64 // targets' ids, for the search
	line           counts
	lineRTT        sample
	rttMin, rttMax Opt[uint64]
	jitter         meanAcc
	bucketBase     int64
	buckets        []bucketAcc
	minuteBase     int64
	covered        []uint64 // one bit per minute of the window: a line ping was sent
	openStarts     []int64  // starts of the open outages, sorted
	firstAnswer    []int64  // per open outage: earliest answered line minute after it; 0 none
}

// validMinute says whether a stored minute can be true.
func validMinute(m Minute) bool {
	neg := func(o Opt[int64]) bool { return o.OK && o.V < 0 }
	return m.Sent >= 0 && m.Lost >= 0 && m.Lost <= m.Sent &&
		!neg(m.RTTMin) && !neg(m.RTTAvg) && !neg(m.RTTMax) && !neg(m.Jitter)
}

func newPingAcc(in Inputs, openStarts []int64) *pingAcc {
	ts := slices.Clone(in.Targets)
	slices.SortStableFunc(ts, func(a, b Target) int { return cmpInt(a.ID, b.ID) })
	ts = slices.CompactFunc(ts, func(a, b Target) bool { return a.ID == b.ID })
	p := &pingAcc{targets: make([]targetAcc, len(ts)), openStarts: openStarts,
		firstAnswer: make([]int64, len(openStarts))}
	p.ids = make([]int64, len(ts))
	for i, t := range ts {
		p.targets[i].Target, p.ids[i] = t, t.ID
	}
	p.bucketBase = floorDiv(in.Start, bucketMs) * bucketMs
	p.buckets = make([]bucketAcc, (in.End-p.bucketBase)/bucketMs+1)
	p.minuteBase = floorDiv(in.Start, minuteMs) * minuteMs
	p.covered = make([]uint64, (in.End-p.minuteBase)/minuteMs/64+1)
	p.reserve(in)
	return p
}

// reserve sizes the samples from the input: one count pass, no growth later.
func (p *pingAcc) reserve(in Inputs) {
	per := make([]int, len(p.targets))
	line := 0
	for i := range in.Minutes {
		if k := p.find(in.Minutes[i].Target); k >= 0 && in.Minutes[i].RTTAvg.OK {
			per[k]++
			if !p.targets[k].Gateway {
				line++
			}
		}
	}
	for k, n := range per {
		p.targets[k].rtt.vals = make([]uint64, 0, n)
	}
	p.lineRTT.vals = make([]uint64, 0, line)
}

// find returns the index of the target with id, or -1.
func (p *pingAcc) find(id int64) int {
	if k, ok := slices.BinarySearch(p.ids, id); ok {
		return k
	}
	return -1
}

// collectPing sums the minutes of enabled targets inside the window and outside own windows.
// A minute outside the window is not counted as invalid; it may still end an open outage.
func collectPing(in Inputs, own spans.Spans, openStarts []int64, rep *Report) *pingAcc {
	p := newPingAcc(in, openStarts)
	for i := range in.Minutes {
		m := &in.Minutes[i]
		inWindow := m.TS >= in.Start && m.TS <= in.End
		if !validMinute(*m) {
			if inWindow {
				rep.Invalid++
			}
			continue
		}
		k := p.find(m.Target)
		if (k < 0 || !p.targets[k].Gateway) && m.Lost < m.Sent {
			p.answered(m.TS)
		}
		if k < 0 || !inWindow || !p.targets[k].Enabled || inOwn(m.TS, own) {
			continue
		}
		if !p.add(m, k) {
			rep.Invalid++
		}
	}
	p.finishAnswers()
	return p
}

// answered records an answered line minute for the latest open outage that started at or
// before it; finishAnswers carries each to the earlier outages.
func (p *pingAcc) answered(ts int64) {
	j := sort.Search(len(p.openStarts), func(i int) bool { return p.openStarts[i] > ts }) - 1
	if j >= 0 && (p.firstAnswer[j] == 0 || ts < p.firstAnswer[j]) {
		p.firstAnswer[j] = ts
	}
}

func (p *pingAcc) finishAnswers() {
	for j := len(p.firstAnswer) - 2; j >= 0; j-- {
		if next := p.firstAnswer[j+1]; next != 0 && (p.firstAnswer[j] == 0 || next < p.firstAnswer[j]) {
			p.firstAnswer[j] = next
		}
	}
}

// inOwn: the minute overlaps an own window (metrics.py@ad3758c:398-399).
func inOwn(ts int64, own spans.Spans) bool {
	for _, w := range own {
		if w.Start < ts+minuteMs && ts < w.End {
			return true
		}
	}
	return false
}

// add sums one minute; false when a sum would overflow (the minute is left out and every sum it
// would have touched loses its loss figure).
func (p *pingAcc) add(m *Minute, k int) bool {
	t := &p.targets[k]
	b := &p.buckets[(m.TS-p.bucketBase)/bucketMs]
	gw := t.Gateway
	if !t.fits(m.Sent, m.Lost) || (!gw && (!p.line.fits(m.Sent, m.Lost) || !b.fits(m.Sent, m.Lost))) {
		t.overflow = true
		if !gw {
			p.line.overflow, b.overflow = true, true
		}
		return false
	}
	t.used = true
	t.add(m.Sent, m.Lost)
	if m.RTTAvg.OK {
		t.rtt.add(dec.U64(m.RTTAvg.V))
	}
	if !gw {
		p.addLine(m, b)
	}
	return true
}

func (p *pingAcc) addLine(m *Minute, b *bucketAcc) {
	if m.Sent > 0 {
		i := (m.TS - p.minuteBase) / minuteMs
		p.covered[i/64] |= 1 << (i % 64)
	}
	p.line.add(m.Sent, m.Lost)
	b.used = true
	b.add(m.Sent, m.Lost)
	if m.RTTAvg.OK {
		v := dec.U64(m.RTTAvg.V)
		p.lineRTT.add(v)
		b.rtt.add(v)
	}
	if m.RTTMin.OK && (!p.rttMin.OK || dec.U64(m.RTTMin.V) < p.rttMin.V) {
		p.rttMin = some(dec.U64(m.RTTMin.V))
	}
	if m.RTTMax.OK && (!p.rttMax.OK || dec.U64(m.RTTMax.V) > p.rttMax.V) {
		p.rttMax = some(dec.U64(m.RTTMax.V))
	}
	if m.Jitter.OK {
		v := dec.U64(m.Jitter.V)
		p.jitter.add(v)
		b.jitter.add(v)
	}
}

// coveredSpans returns the covered minutes as sorted, merged spans.
func (p *pingAcc) coveredSpans() spans.Spans {
	var out spans.Spans
	for w, word := range p.covered {
		for word != 0 {
			bit := bits.TrailingZeros64(word)
			word &^= 1 << bit
			ts := p.minuteBase + (int64(w)*64+int64(bit))*minuteMs
			if last := len(out) - 1; last >= 0 && out[last].End == ts {
				out[last].End = ts + minuteMs
				continue
			}
			out = append(out, spans.Span{Start: ts, End: ts + minuteMs})
		}
	}
	return out
}

func floorDiv(a, b int64) int64 {
	q := a / b
	if a%b != 0 && a < 0 {
		q--
	}
	return q
}
