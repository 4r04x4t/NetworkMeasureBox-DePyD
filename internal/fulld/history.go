package fulld

import (
	"context"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"nmb/internal/clock"
	"nmb/internal/probe/result"
	"nmb/internal/routerd"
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
	st  *sqlite.Store
	clk clock.Clock
	ids []int64 // store target id per probe target index
	// rtt is the round trip the engine booked for each target's request just before its
	// Answered outcome (same goroutine, so no lock), keyed by its send time.
	rtt     []pendingRTT
	ch      chan store.Sample
	dropped atomic.Int64
	stop    chan struct{}
	done    chan struct{}
	once    sync.Once
	// closeStore closes the store after the last flush (openHistory); nil: the caller's.
	closeStore func() error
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

// Close writes what is queued, stops the writer and closes the store it opened (final rollup
// and snapshot), waiting d at most; the store's close goes on past d.
func (h *History) Close(d time.Duration) {
	fin := make(chan struct{})
	go func() {
		defer close(fin)
		h.once.Do(func() { close(h.stop) })
		<-h.done
		if h.closeStore != nil {
			_ = h.closeStore()
		}
	}()
	t := h.clk.NewTimer(d)
	defer t.Stop()
	select {
	case <-fin:
	case <-t.C():
	}
}

// historyFolder is the name of the database's folders under RunRoot (the live file, in RAM) and
// StateRoot (the persistent copy); the unit makes both (RuntimeDirectory=, StateDirectory=).
const historyFolder = "nmbd-db"

// historyProfile is the store's memory profile until C-08's Effective(cfg, mem) is wired
// (brief C-02 2.2 fallback): standard fits the Pi 4 and the PC.
const historyProfile = "standard"

// openHistory opens the store in its two folders and the probe's sink on it (ProbeConfig.History).
// The run folder is made 0750 by the unit like the daemon's own; the store wants no group access,
// so the daemon, its owner, takes the group bits away first.
func (p Places) openHistory(clk clock.Clock) (routerd.HistorySink, error) {
	run := filepath.Join(p.RunRoot, historyFolder)
	if err := os.Chmod(run, 0o700); err != nil {
		return nil, err
	}
	st, err := sqlite.Open(sqlite.Options{Dir: run, PersistDir: filepath.Join(p.StateRoot, historyFolder),
		Profile: sqlite.Profiles[historyProfile], Clock: clk, Synced: syncedNow})
	if err != nil {
		return nil, err
	}
	h, err := NewHistory(context.Background(), st, clk, Targets())
	if err != nil {
		_ = st.Close()
		return nil, err
	}
	h.closeStore = st.Close
	return h, nil
}

// syncedNow is the kernel's clock-sync state; not known counts as not synchronised, so
// retention deletes nothing by age (brief C-02 2.6).
func syncedNow() bool {
	s, known := routerd.ClockSynced()
	return s && known
}
