package figures

import (
	"slices"

	"nmb/internal/ownaction/spans"
	"nmb/internal/report/figures/dec"
)

// bucketMs is the timeline's bucket (15 minutes, metrics.py@ad3758c:420).
const bucketMs = 15 * minuteMs

// PingSummary are the line's ping figures (line targets only, KF-0105).
type PingSummary struct {
	Sent, Lost int64
	LossPct    Opt[dec.Fixed] // 2 decimals; unknown without a ping sent
	// RTT: mean, median, p95 and stddev over the minute averages; Min and Max from the minutes'
	// own minimum and maximum (F-05 Q1).
	RTT    Stats
	Jitter Opt[dec.Fixed] // mean of the minute jitters, ms
}

// TargetStats is one enabled target's figures (the gateway included), ordered by id.
type TargetStats struct {
	ID         int64
	Gateway    bool
	Sent, Lost int64
	LossPct    Opt[dec.Fixed] // unknown with nothing sent (F-05 P8)
	AvgRTT     Opt[dec.Fixed]
	P95RTT     Opt[dec.Fixed]
}

// Bucket is one 15-minute point of the line's timeline.
type Bucket struct {
	TS      int64
	RTT     Opt[dec.Fixed]
	LossPct Opt[dec.Fixed] // unknown with nothing sent (F-05 P8)
	Jitter  Opt[dec.Fixed]
}

type accum struct {
	sent, lost int64
	rtt        sample
}

type pingAcc struct {
	line              accum
	rttMin, rttMax    Opt[uint64]
	jitter            sample
	targets           map[int64]*accum
	buckets           map[int64]*bucketAcc
	lineAnswered      []int64 // start of every answered line minute (any target, own windows too)
	coveredLineMinute []int64 // start of every line minute with a ping sent
}

type bucketAcc struct {
	accum
	jitter sample
}

// validMinute says whether a stored minute can be true.
func validMinute(m Minute) bool {
	neg := func(o Opt[int64]) bool { return o.OK && o.V < 0 }
	return m.Sent >= 0 && m.Lost >= 0 && m.Lost <= m.Sent &&
		!neg(m.RTTMin) && !neg(m.RTTAvg) && !neg(m.RTTMax) && !neg(m.Jitter)
}

// collectPing sums the minutes of enabled targets inside the window and outside own windows.
func collectPing(in Inputs, own spans.Spans, rep *Report) *pingAcc {
	tg := make(map[int64]Target, len(in.Targets))
	for _, t := range in.Targets {
		tg[t.ID] = t
	}
	n := len(in.Minutes)
	p := &pingAcc{targets: map[int64]*accum{}, buckets: map[int64]*bucketAcc{},
		lineAnswered: make([]int64, 0, n), coveredLineMinute: make([]int64, 0, n)}
	p.line.rtt.vals = make([]uint64, 0, n)
	for _, m := range in.Minutes {
		if !validMinute(m) {
			rep.Invalid++
			continue
		}
		t, known := tg[m.Target]
		if (!known || !t.Gateway) && m.Lost < m.Sent {
			p.lineAnswered = append(p.lineAnswered, m.TS)
		}
		if !known || !t.Enabled || m.TS < in.Start || m.TS > in.End || inOwn(m.TS, own) {
			continue
		}
		p.add(m, t.Gateway)
	}
	slices.Sort(p.lineAnswered)
	return p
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

func (p *pingAcc) add(m Minute, gateway bool) {
	t := p.targets[m.Target]
	if t == nil {
		t = &accum{}
		p.targets[m.Target] = t
	}
	t.sent, t.lost = t.sent+m.Sent, t.lost+m.Lost
	if m.RTTAvg.OK {
		t.rtt.add(dec.U64(m.RTTAvg.V))
	}
	if gateway {
		return
	}
	if m.Sent > 0 {
		p.coveredLineMinute = append(p.coveredLineMinute, m.TS)
	}
	p.line.sent, p.line.lost = p.line.sent+m.Sent, p.line.lost+m.Lost
	if m.RTTAvg.OK {
		p.line.rtt.add(dec.U64(m.RTTAvg.V))
	}
	if m.RTTMin.OK && (!p.rttMin.OK || dec.U64(m.RTTMin.V) < p.rttMin.V) {
		p.rttMin = some(dec.U64(m.RTTMin.V))
	}
	if m.RTTMax.OK && (!p.rttMax.OK || dec.U64(m.RTTMax.V) > p.rttMax.V) {
		p.rttMax = some(dec.U64(m.RTTMax.V))
	}
	if m.Jitter.OK {
		p.jitter.add(dec.U64(m.Jitter.V))
	}
	p.addBucket(m)
}

func (p *pingAcc) addBucket(m Minute) {
	k := floorDiv(m.TS, bucketMs) * bucketMs
	b := p.buckets[k]
	if b == nil {
		b = &bucketAcc{}
		p.buckets[k] = b
	}
	b.sent, b.lost = b.sent+m.Sent, b.lost+m.Lost
	if m.RTTAvg.OK {
		b.rtt.add(dec.U64(m.RTTAvg.V))
	}
	if m.Jitter.OK {
		b.jitter.add(dec.U64(m.Jitter.V))
	}
}

func floorDiv(a, b int64) int64 {
	q := a / b
	if a%b != 0 && a < 0 {
		q--
	}
	return q
}

// lossPct is lost/sent in percent, 2 decimals; unknown with nothing sent.
func lossPct(lost, sent int64) Opt[dec.Fixed] {
	if sent <= 0 {
		return Opt[dec.Fixed]{}
	}
	return optFixed(dec.Ratio(dec.U64(lost), dec.U64(sent), pct, placesRatioPct))
}

// fill writes the ping figures into the report.
func (p *pingAcc) fill(in Inputs, rep *Report) {
	s := &rep.Ping
	s.Sent, s.Lost = p.line.sent, p.line.lost
	s.LossPct = lossPct(s.Lost, s.Sent)
	s.RTT = p.line.rtt.stats(usPerMs, shiftMs)
	s.RTT.Min, s.RTT.Max = Opt[dec.Fixed]{}, Opt[dec.Fixed]{}
	if p.rttMin.OK {
		s.RTT.Min = value(p.rttMin.V, usPerMs)
	}
	if p.rttMax.OK {
		s.RTT.Max = value(p.rttMax.V, usPerMs)
	}
	s.Jitter = p.jitter.mean(usPerMs, placesValue)
	gw := map[int64]bool{}
	for _, t := range in.Targets {
		gw[t.ID] = t.Gateway
	}
	for _, id := range sortedKeys(p.targets) {
		a := p.targets[id]
		st := a.rtt.stats(usPerMs, shiftMs)
		rep.Targets = append(rep.Targets, TargetStats{ID: id, Gateway: gw[id], Sent: a.sent, Lost: a.lost,
			LossPct: lossPct(a.lost, a.sent), AvgRTT: st.Mean, P95RTT: st.P95})
	}
	for _, ts := range sortedKeys(p.buckets) {
		b := p.buckets[ts]
		rep.Buckets = append(rep.Buckets, Bucket{TS: ts, RTT: b.rtt.mean(usPerMs, placesValue),
			LossPct: lossPct(b.lost, b.sent), Jitter: b.jitter.mean(usPerMs, placesValue)})
	}
}

func sortedKeys[V any](m map[int64]V) []int64 {
	keys := make([]int64, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
