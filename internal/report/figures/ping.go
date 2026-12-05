package figures

import (
	"math"

	"nmb/internal/report/figures/dec"
)

// bucketMs is the timeline's bucket (15 minutes, metrics.py@ad3758c:420).
const bucketMs = 15 * minuteMs

// PingSummary are the line's ping figures (line targets only, KF-0105).
type PingSummary struct {
	Sent, Lost int64
	LossPct    Opt[dec.Fixed] // 2 decimals; unknown without a ping sent or after an overflow
	// Overflow: a sum of Sent or Lost would not fit in 64 bits; those rows are counted in
	// Report.Invalid and the loss is not shown (brief 4.2, checked adds).
	Overflow bool
	// RTT: mean, median, p95 and stddev over the minute averages; Min and Max from the minutes'
	// own minimum and maximum (F-05 Q1).
	RTT    Stats
	Jitter Opt[dec.Fixed] // mean of the minute jitters, ms
}

// LossKnown says whether the line's loss is a figure.
func (s PingSummary) LossKnown() bool { return s.Sent > 0 && !s.Overflow }

// TargetStats is one enabled target's figures (the gateway included), ordered by id.
type TargetStats struct {
	ID         int64
	Gateway    bool
	Sent, Lost int64
	LossPct    Opt[dec.Fixed] // unknown with nothing sent (F-05 P8) or after an overflow
	AvgRTT     Opt[dec.Fixed]
	P95RTT     Opt[dec.Fixed]
}

// Bucket is one 15-minute point of the line's timeline.
type Bucket struct {
	TS      int64
	RTT     Opt[dec.Fixed]
	LossPct Opt[dec.Fixed] // unknown with nothing sent (F-05 P8) or after an overflow
	Jitter  Opt[dec.Fixed]
}

// counts are checked sums of sent and lost pings.
type counts struct {
	sent, lost int64
	overflow   bool
}

// fits says whether adding s and l (both >= 0) keeps both sums within int64.
func (c *counts) fits(s, l int64) bool { return s <= math.MaxInt64-c.sent && l <= math.MaxInt64-c.lost }

func (c *counts) add(s, l int64) { c.sent, c.lost = c.sent+s, c.lost+l }

// loss is lost/sent in percent, 2 decimals; unknown with nothing sent or after an overflow.
func (c *counts) loss() Opt[dec.Fixed] {
	if c.sent <= 0 || c.overflow {
		return Opt[dec.Fixed]{}
	}
	return optFixed(dec.Ratio(dec.U64(c.lost), dec.U64(c.sent), pct, placesRatioPct))
}

// meanAcc keeps what a mean needs: the exact sum and the count.
type meanAcc struct {
	sum dec.Sum
	n   uint64
}

func (m *meanAcc) add(v uint64) {
	m.sum.Add(v)
	m.n++
}

func (m *meanAcc) mean(unit uint64) Opt[dec.Fixed] {
	den, ok := mulOK(m.n, unit)
	if m.n == 0 || !ok {
		return Opt[dec.Fixed]{}
	}
	return optFixed(dec.Ratio128(m.sum.Hi, m.sum.Lo, den, 1, placesValue))
}

// fill writes the ping figures into the report.
func (p *pingAcc) fill(rep *Report) {
	s := &rep.Ping
	s.Sent, s.Lost, s.Overflow = p.line.sent, p.line.lost, p.line.overflow
	s.LossPct = p.line.loss()
	s.RTT = p.lineRTT.stats(usPerMs, shiftMs)
	s.RTT.Min, s.RTT.Max = Opt[dec.Fixed]{}, Opt[dec.Fixed]{}
	if p.rttMin.OK {
		s.RTT.Min = value(p.rttMin.V, usPerMs)
	}
	if p.rttMax.OK {
		s.RTT.Max = value(p.rttMax.V, usPerMs)
	}
	s.Jitter = p.jitter.mean(usPerMs)
	for i := range p.targets {
		a := &p.targets[i]
		if !a.used {
			continue
		}
		st := a.rtt.stats(usPerMs, shiftMs)
		rep.Targets = append(rep.Targets, TargetStats{ID: a.ID, Gateway: a.Gateway, Sent: a.sent, Lost: a.lost,
			LossPct: a.loss(), AvgRTT: st.Mean, P95RTT: st.P95})
	}
	for i := range p.buckets {
		b := &p.buckets[i]
		if !b.used {
			continue
		}
		rep.Buckets = append(rep.Buckets, Bucket{TS: p.bucketBase + int64(i)*bucketMs, RTT: b.rtt.mean(usPerMs),
			LossPct: b.loss(), Jitter: b.jitter.mean(usPerMs)})
	}
}
