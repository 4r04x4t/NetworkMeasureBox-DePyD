package routerd

import (
	"bytes"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/probe/minute"
	"nmb/internal/statefile"
	"nmb/internal/web/lite"
)

// The ping history of the web page (package RTDONE): the minute files of the data place
// (pm-YYYYMMDDTHH[-n].txt, measurefiles.go) read one file at a time, each bounded by the
// place's file rule (16 KiB on the router), and summed over the targets into buckets. A request
// reads at most lite.MaxHistoryHours hours; one read runs at a time and the next one waits
// historyEvery, so a client that asks again and again gets 503 busy and never keeps the stick
// (or the RAM store) busy.

const historyEvery = 250 * time.Millisecond

// historyGate is the read rate of the history.
type historyGate struct {
	clk  clock.Clock
	data DataPlace

	mu      sync.Mutex
	reading bool
	last    clock.Mono
}

// Page answers one request or lite.ErrBusy.
func (g *historyGate) Page(from int64, hours, step int) (lite.HistoryPage, error) {
	g.mu.Lock()
	if g.reading || (!g.last.IsZero() && g.clk.Mono().Sub(g.last) < historyEvery) {
		g.mu.Unlock()
		return lite.HistoryPage{}, lite.ErrBusy
	}
	g.reading, g.last = true, g.clk.Mono()
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		g.reading = false
		g.mu.Unlock()
	}()
	return readHistory(g.data, from, hours, step)
}

// bucket sums one bucket's minutes.
type bucket struct {
	sent, lost, answered int64
	rttSum               int64 // µs times answers
}

// readHistory sums the minute files of hours hours from from. A missing place or file is no
// data (an empty page), a line that is not format 2 is skipped.
func readHistory(data DataPlace, from int64, hours, step int) (lite.HistoryPage, error) {
	page := lite.HistoryPage{From: from, Hours: hours, Step: step}
	if data.Path == "" {
		return page, nil
	}
	ops := data.Ops
	if ops == nil {
		ops = statefile.SystemOps()
	}
	root, err := statefile.OpenRootWith(ops, dataLabel, data.Path, data.Rule)
	if err != nil {
		if statefile.ReasonOf(err) == statefile.ReasonMissing {
			return page, nil
		}
		return page, err
	}
	defer func() { _ = root.Close() }()
	stepSec := int64(step) * 60
	buckets := make([]bucket, (int64(hours)*3600+stepSec-1)/stepSec)
	for h := range int64(hours) {
		hour := from/3600 + h
		for part := 1; part <= maxParts; part++ {
			b, err := root.Read(partName(hour, part), data.File)
			if err != nil {
				break // no further part of this hour
			}
			addLines(buckets, b, from, stepSec)
		}
	}
	for i, k := range buckets {
		if k.sent == 0 {
			continue
		}
		rtt := int64(-1)
		if k.answered > 0 {
			rtt = k.rttSum / k.answered
		}
		page.Points = append(page.Points, lite.HistoryPoint{from + int64(i)*stepSec, k.sent, k.lost, rtt})
	}
	return page, nil
}

// addLines adds the minutes of one file (its header and bad lines skipped) to the buckets.
func addLines(buckets []bucket, b []byte, from, stepSec int64) {
	for len(b) > 0 {
		var line []byte
		line, b, _ = bytes.Cut(b, []byte{'\n'})
		s, _, err := minute.ParseLine(string(line))
		if err != nil {
			continue
		}
		i := (s.Minute*60 - from) / stepSec
		if i < 0 || i >= int64(len(buckets)) {
			continue
		}
		k := &buckets[i]
		k.sent += int64(s.Sent)
		k.lost += int64(s.Lost)
		if s.HasRTT {
			n := int64(s.Sent - s.Lost)
			k.answered += n
			k.rttSum += int64(s.Avg) * n
		}
	}
}
