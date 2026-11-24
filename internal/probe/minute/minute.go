// Package minute holds the probe's minute statistics (package M-01, brief docs/briefs/M-01.md
// 3.6.2, 3.7): the samples of one target in one wall-clock minute in send order, the summary
// of a finished minute by the formulas of ping_minute (F-04b 3.5.4, C-02's spec/db/rollup.md),
// and the RFC 3550 jitter estimator. All in integers (the router has no FPU): round trips are
// whole microseconds, 0 marks a request without an answer.
//
// The summary's figures: sent (all samples, lost included), lost, split into lost by timeout and
// lost because the network refused the send (unsendable: nothing left the box), the due
// requests that are no sample (not measured, dropped), and over the answered samples:
// min, avg = floor(sum/n), max, p95 by nearest rank (0-based index (95n+99)/100 - 1 of the
// sorted round trips, O-F04-031), and jitter = floor(sum |d| / (n-1)) over consecutive answered
// round trips in send order (the stored ping_minute figure; at least two answers). The RFC 3550
// estimator (6.4.1 and appendix A.8: J += (|D| - J)/16, here on round-trip differences) is
// carried from minute to minute per target and reported as its value at the minute's end; the
// two are different figures and are named apart (NF-M01-9). A figure that was not measured is
// absent (Has* false), never 0.
package minute

import "slices"

// Lost marks a request that has no answer in a minute's samples.
const Lost uint32 = 0

// voided marks a request that was sent but whose outcome cannot be known (its socket ended
// while it was in flight): it is not measured and in no figure but NotMeasured.
const voided uint32 = 1<<32 - 1

// Acc is one target's samples of one minute, in send order. Its buffer is made once and reused.
type Acc struct {
	Minute int64 // the minute: wall ms of its start / 60000
	Used   bool
	rtt    []uint32
	// Unsendable counts the lost samples whose send failed because the network refused it (no
	// route, link down): they are lost like a timeout (KF-0025, brief 3.5), and counted apart so
	// that a minute whose every loss is unsendable reads as "nothing left the box".
	Unsendable int
	// NotMeasured counts the due requests of the minute that are no sample: a send the probe or
	// the box failed (EPERM, ENOBUFS, ...), and requests in flight when their socket ended.
	NotMeasured int
	// Dropped counts due requests that were not sent because the buffer was full (a wall
	// clock that went back stretches a minute).
	Dropped int
}

// NewAcc makes an accumulator for at most n samples a minute.
func NewAcc(n int) Acc { return Acc{rtt: make([]uint32, 0, n)} }

// Reset starts the accumulator on a new minute.
func (a *Acc) Reset(minute int64) {
	a.Minute, a.Used, a.rtt = minute, true, a.rtt[:0]
	a.Unsendable, a.NotMeasured, a.Dropped = 0, 0, 0
}

// Full says that the buffer takes no more request (the caller does not send then: Drop).
func (a *Acc) Full() bool { return len(a.rtt) == cap(a.rtt) }

// Drop records a due request that was not sent because the buffer was full.
func (a *Acc) Drop() { a.Dropped++ }

// Add records a request sent in the minute (no answer yet) and returns its index, or -1 when
// the buffer is full (counted as dropped).
func (a *Acc) Add() int {
	if a.Full() {
		a.Dropped++
		return -1
	}
	a.rtt = append(a.rtt, Lost)
	return len(a.rtt) - 1
}

// AddUnsendable records a request the network refused to send: a lost sample.
func (a *Acc) AddUnsendable() int {
	i := a.Add()
	if i >= 0 {
		a.Unsendable++
	}
	return i
}

// NotSent records a due request that is no sample (a local send failure).
func (a *Acc) NotSent() { a.NotMeasured++ }

// Void turns the sample at index i, still without an answer, into a request not measured.
func (a *Acc) Void(i int) {
	if i >= 0 && i < len(a.rtt) && a.rtt[i] == Lost {
		a.rtt[i] = voided
		a.NotMeasured++
	}
}

// Answer stores the round trip of the request at index i (at least 1 µs, below voided).
func (a *Acc) Answer(i int, us uint32) {
	if i >= 0 && i < len(a.rtt) && us > 0 && a.rtt[i] == Lost {
		a.rtt[i] = min(us, voided-1)
	}
}

// Summary is one target's finished minute. Sent = Lost + answered samples; Lost = LostTimeout
// + LostUnsendable. NotMeasured and Dropped are due requests that are no sample.
type Summary struct {
	Minute                      int64 // wall ms of the minute's start / 60000
	Target                      int   // the target's index in the probe's list
	Sent, Lost                  int
	LostTimeout, LostUnsendable int
	NotMeasured, Dropped        int
	HasRTT                      bool
	Min, Avg, Max, P95          uint32
	HasJitter                   bool
	Jitter                      uint32 // mean |difference| of consecutive answered round trips
	HasRFC3550                  bool
	RFC3550                     uint32 // the RFC 3550 estimator at the minute's end
}

// Jitter3550 is the RFC 3550 estimator of one target, in units of 1/16 µs (appendix A.8).
type Jitter3550 struct {
	j16  int64
	last uint32
	has  bool // a previous answered round trip exists
	n    int  // differences seen
}

// Next takes one answered round trip in send order.
func (j *Jitter3550) Next(us uint32) {
	if j.has {
		d := int64(us) - int64(j.last)
		if d < 0 {
			d = -d
		}
		j.j16 += d - ((j.j16 + 8) >> 4)
		j.n++
	}
	j.last, j.has = us, true
}

// Value is the estimate in whole µs; false before the first difference.
func (j *Jitter3550) Value() (uint32, bool) {
	if j.n == 0 {
		return 0, false
	}
	return uint32(j.j16 >> 4), true // #nosec G115 -- J stays below the largest difference, < 2^32
}

// Summarize finishes the minute of target. j carries the RFC 3550 estimator across minutes;
// scratch has room for the minute's samples (the sort works there, so nothing is allocated).
func (a *Acc) Summarize(target int, j *Jitter3550, scratch []uint32) Summary {
	s := Summary{Minute: a.Minute, Target: target, LostUnsendable: a.Unsendable, NotMeasured: a.NotMeasured, Dropped: a.Dropped}
	ok := scratch[:0]
	var sum, absd uint64
	var prev uint32
	for _, us := range a.rtt {
		switch us {
		case voided:
			continue
		case Lost:
			s.Lost++
			continue
		}
		if len(ok) > 0 {
			absd += uint64(diff(us, prev))
		}
		prev = us
		sum += uint64(us)
		ok = append(ok, us)
		j.Next(us)
	}
	s.Sent = s.Lost + len(ok)
	s.LostTimeout = s.Lost - s.LostUnsendable
	s.RFC3550, s.HasRFC3550 = j.Value()
	n := uint64(len(ok))
	if n == 0 {
		return s
	}
	slices.Sort(ok)
	s.HasRTT = true
	s.Min, s.Max = ok[0], ok[n-1]
	s.Avg = uint32(sum / n) // #nosec G115 -- a mean of uint32 values
	s.P95 = ok[(95*n+99)/100-1]
	if n >= 2 {
		s.HasJitter, s.Jitter = true, uint32(absd/(n-1)) // #nosec G115 -- a mean of uint32 differences
	}
	return s
}

func diff(a, b uint32) uint32 {
	if a > b {
		return a - b
	}
	return b - a
}
