package fulld

import (
	"context"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"nmb/internal/clock"
	"nmb/internal/probe/result"
	"nmb/internal/store"
	"nmb/internal/store/sqlite"
)

// The history sink of the general build (package S-02x, brief C-02 2.3 and 2.5): the probe's
// raw samples go into the store; the store computes the minute rows itself (Rollup). The engine
// never waits: a full queue drops the sample and counts it.
const (
	historyQueue = 4096             // samples between the engine and the writer: 8.5 min of 4 targets at 2 Hz
	historyFlush = 10 * time.Second // one AddSamples batch per flush (the probe's 10 s batch, REQ-AR-0024)
	historyRole  = "Public DNS"     // every default target is a public resolver (probeTargets)
)

// History feeds one open store from the probe.
type History struct {
	st      *sqlite.Store
	clk     clock.Clock
	ids     []int64 // store target id per probe target index
	// rtt is the round trip the engine booked for each target's request just before its
	// Answered outcome (same goroutine, so no lock), keyed by its send time.
	rtt []pendingRTT
	ch      chan store.Sample
	dropped atomic.Int64
	stop    chan struct{}
	done    chan struct{}
	once    sync.Once
}

// NewHistory makes sure every probe target has its row and starts the writer.
func NewHistory(ctx context.Context, st *sqlite.Store, clk clock.Clock, targets []netip.Addr) (*History, error) {
	h := &History{st: st, clk: clk, ch: make(chan store.Sample, historyQueue),
		stop: make(chan struct{}), done: make(chan struct{})}
	for _, a := range targets {
		r, err := st.EnsureTarget(ctx, a.String(), a.String(), historyRole)
		if err != nil {
			return nil, err
		}
		h.ids = append(h.ids, r.ID)
	}
	h.rtt = make([]pendingRTT, len(h.ids))
	go h.run()
	return h, nil
}

type pendingRTT struct {
	txWallMs int64
	rtt      time.Duration
	set      bool
}

// RTT is ProbeConfig.RTT: the booked round trip of an answered request.
func (h *History) RTT(target int, txWallMs int64, rtt time.Duration) {
	if target >= 0 && target < len(h.rtt) {
		h.rtt[target] = pendingRTT{txWallMs, rtt, true}
	}
}

// Sample is ProbeConfig.Samples: one request's outcome. A request that is no sample
// (NotMeasured) is not stored; a lost one is stored without an RTT (unknown, never 0).
func (h *History) Sample(r result.Result) {
	if r.Outcome == result.NotMeasured || r.Target < 0 || r.Target >= len(h.ids) {
		return
	}
	x := store.Sample{TargetID: h.ids[r.Target], TS: time.UnixMilli(r.TxWallMs).UTC()}
	if p := h.rtt[r.Target]; r.Outcome == result.Answered && p.set && p.txWallMs == r.TxWallMs && p.rtt > 0 {
		x.RTTus = store.Some(max(p.rtt.Microseconds(), 1))
	}
	h.rtt[r.Target] = pendingRTT{}
	select {
	case h.ch <- x:
	default:
		h.dropped.Add(1)
	}
}

// Dropped is the number of samples a full queue dropped.
func (h *History) Dropped() int64 { return h.dropped.Load() }

func (h *History) run() {
	defer close(h.done)
	t := h.clk.NewTicker(historyFlush)
	defer t.Stop()
	for {
		select {
		case <-h.stop:
			h.flush()
			return
		case <-t.C():
			h.flush()
		}
	}
}

func (h *History) flush() {
	var batch []store.Sample
	for {
		select {
		case x := <-h.ch:
			batch = append(batch, x)
			if len(batch) < sqlite.TxMaxRows {
				continue
			}
		default:
		}
		if len(batch) == 0 {
			return
		}
		if _, _, err := h.st.AddSamples(context.Background(), batch); err != nil {
			h.dropped.Add(int64(len(batch)))
		}
		batch = batch[:0]
	}
}

// Close writes what is queued and stops the writer; the store is the caller's to close.
func (h *History) Close() {
	h.once.Do(func() { close(h.stop) })
	<-h.done
}
