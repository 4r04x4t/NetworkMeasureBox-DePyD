package routerd

import (
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/web/lite"
)

// The speed rows of the web page, kept off the daemon's loop (package RT-WEB-1 round 2, finding
// a). A page of rows is read from the stick under the store's lock, and the daemon's loop takes
// that lock too (speedTick: Check, every minute), on the goroutine that also runs the probe's
// ticks. So a client that asks again and again must not reach the store again and again. The
// gate lets one read through at a time, and at most one every webResultsEvery for the newest
// page and one for all older pages together (the newest has its own share, so that paging back
// cannot starve the page every open asks for). In between, the newest page is answered from the
// copy of its last read (at most webResultsEvery old), and an older page is 503 busy with
// Retry-After. However hard the LAN hammers, the loop waits for at most two page reads per
// webResultsEvery, each bounded by the stick's own read time.

// webResultsEvery is the least time between two reads of the store for the web page (per share).
const webResultsEvery = time.Second

// resultsGate bounds the reads of read.
type resultsGate struct {
	clk  clock.Clock
	read func(before int64, limit int) (lite.ResultPage, error)

	mu      sync.Mutex // guards the fields below; never held during a read
	reading bool
	last    [2]clock.Mono // when the last read of the newest page [0] and of an older one [1] began
	newest  lite.ResultPage
	limit   int // the limit of newest; 0: no copy
}

// Page answers one request for rows.
func (g *resultsGate) Page(before int64, limit int) (lite.ResultPage, error) {
	share := 0
	if before > 0 {
		share = 1
	}
	g.mu.Lock()
	if last := g.last[share]; g.reading || (!last.IsZero() && g.clk.Mono().Sub(last) < webResultsEvery) {
		page, ok := g.newest, share == 0 && g.limit == limit
		g.mu.Unlock()
		if !ok {
			return lite.ResultPage{}, lite.ErrBusy
		}
		return page, nil
	}
	g.reading, g.last[share] = true, g.clk.Mono()
	g.mu.Unlock()
	page, err := g.read(before, limit)
	g.mu.Lock()
	g.reading = false
	if err == nil && share == 0 {
		g.newest, g.limit = page, limit
	}
	g.mu.Unlock()
	return page, err
}
