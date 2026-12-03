package routerd

import (
	"context"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"nmb/internal/clock"
	"nmb/internal/probe/echo"
	"nmb/internal/probe/engine"
	"nmb/internal/probe/minute"
	"nmb/internal/probe/result"
	"nmb/internal/statefile"
)

// The measuring of the router daemon (package M-01, router addendum; docs/briefs/M-01-notes.md):
// the ICMP probe engine (internal/probe/engine) on its own goroutine, the recorder of its
// minute summaries on another (measurefiles.go), and what the status record and the log show
// of both (measurestatus.go). The daemon's loop never waits for either: the engine hands each
// finished minute over a bounded channel (a full channel drops it and counts it), and the
// recorder's file writes, to the RAM run folder or the USB data stick, happen on its goroutine.
// A panic in either ends the daemon with the fixed panic line, as one of the status server does.

// ProbeConfig is what the daemon measures; nil in Deps: it measures nothing.
type ProbeConfig struct {
	Targets  []netip.Addr
	Interval time.Duration
	// AllowLoopback: see engine.Config; the trace helper's alone.
	AllowLoopback bool
	// Open makes an echo socket that reads the given clock (sock.Open on the router; the ICMP
	// fake in tests).
	Open func(echo.Family, clock.Clock) (engine.Conn, error)
	// Random fills the engine's nonce: internal/statefile/kernrand on the router, never crypto/rand.
	Random func([]byte) error
	// Data is the place of the minute files on the USB data stick; a zero Path: none.
	Data DataPlace
	// Outage is the outage engine's part (package M-02a; outage.go).
	Outage OutageConfig
	// Samples, when set (the general build only, samples_general.go), takes every request's
	// outcome for the history database; it must not block.
	Samples func(result.Result)
	// started, when set (the tests of this package), gets the engine once it runs.
	started func(*engine.Engine)
}

// DataPlace is a folder on removable storage, opened anew for each write (a stick that was
// pulled is never written through an old handle).
type DataPlace struct {
	Path string
	Rule statefile.DirRule
	File statefile.FileRule
	Ops  statefile.Ops // nil: the real system calls
}

const (
	// resultQueue is the room for finished minutes between the engine and the recorder: 64
	// target-minutes, 16 minutes of the router's 4 targets.
	resultQueue = 64
	// engineStopBound is how long the stop waits for the engine: it resolves the requests in
	// flight (engine.Timeout at most) and emits the minute that is over (M-01 round 3, brief
	// 3.6.1). measureStopBound is the wait for the recorder's last write.
	engineStopBound  = engine.Timeout + 200*time.Millisecond
	measureStopBound = 300 * time.Millisecond
)

// Codes of the stop line's stop_cut: the first part of the stop that its share did not let end.
const (
	cutProbe      = "probe"
	cutRecorder   = "recorder"
	cutSpeedStore = "speed_store"
	// the speed runner (package M-04a): a test that did not end when it was cancelled
	cutSpeedRunner = "speed_runner"
)

// measure is the running probe.
type measure struct {
	eng     *engine.Engine
	rec     *recorder
	cancel  context.CancelFunc
	engDone chan struct{}
	recDone chan struct{}
	results chan minute.Summary
	dropped atomic.Uint64
	// broken is closed when a goroutine of the probe panicked.
	broken chan struct{}
	once   sync.Once
	// What the loop last reported (measurestatus.go).
	unavailableTS int64
	// notMeasuringTS: since when (wall ms) the socket is open but no sample is made; lastSent
	// the samples at the last tick; lastSendError the errno code last logged.
	notMeasuringTS int64
	lastSent       uint64
	ticked         bool
	lastSendError  string
	lastReason     string
	lastStore      storeState
	firstLogged    bool
}

// startMeasure makes and starts the engine and the recorder. A configuration the engine
// refuses is one line and no probe.
func (dm *daemon) startMeasure(cfg *ProbeConfig) {
	if cfg == nil {
		return
	}
	ms := &measure{results: make(chan minute.Summary, resultQueue), engDone: make(chan struct{}),
		recDone: make(chan struct{}), broken: make(chan struct{})}
	deps := engine.Deps{Clock: dm.clock, Open: func(f echo.Family) (engine.Conn, error) { return cfg.Open(f, dm.clock) },
		Random: cfg.Random, Emit: ms.emit}
	var jobs chan outageJob
	if ow := dm.outage; ow != nil {
		deps.Result, jobs = ow.feed, ow.jobs
	}
	chainSamples(cfg, &deps)
	eng, err := engine.New(engine.Config{Targets: cfg.Targets, Interval: cfg.Interval, AllowLoopback: cfg.AllowLoopback}, deps)
	if err != nil {
		dm.log.emit(record{level: levelWarn, event: eventProbeUnavailable, msg: "probe not started",
			values: []kv{{"reason", reasonProbeConfig}}})
		return
	}
	ms.eng = eng
	if dm.outage != nil {
		dm.outage.inFlight = eng.OldestInFlight // before the engine's goroutine starts
	}
	ms.rec = newRecorder(dm.dir, dm.rule, cfg.Data, cfg.Targets)
	ms.rec.seal = &dm.seal
	sweepOutageTemp(cfg.Outage.Stick)
	dm.startOutage()
	ctx, cancel := context.WithCancel(context.Background())
	ms.cancel = cancel
	fail := func() { ms.once.Do(func() { close(ms.broken) }) }
	spawn(func() {
		defer close(ms.engDone)
		_ = eng.Run(ctx)
	}, fail)
	spawn(func() {
		defer close(ms.recDone)
		ms.rec.run(ms.results, jobs, dm.outage)
	}, fail)
	dm.measure = ms
	if cfg.started != nil {
		cfg.started(eng)
	}
	dm.log.emit(record{level: levelInfo, event: "probe_start", msg: "probe started",
		values: []kv{{"targets", int64(len(cfg.Targets))}, {"interval_ms", cfg.Interval.Milliseconds()}}})
}

// emit is the engine's Emit: it never blocks.
func (ms *measure) emit(s minute.Summary) {
	select {
	case ms.results <- s:
	default:
		ms.dropped.Add(1)
	}
}

// brokenChan is the channel the loop watches; nil without a probe (never ready).
func (dm *daemon) measureBroken() <-chan struct{} {
	if dm.measure == nil {
		return nil
	}
	return dm.measure.broken
}

// stopMeasure ends the engine, which resolves its requests in flight and emits the minute that
// is over (the minute still open is not written: it would show a short count), waited for
// engineStopBound at most; then the recorder writes what it holds, measureStopBound at most.
// Neither wait goes past until (package DIAG-1: the run marker is written before, and the stop
// keeps inside StopBound); a part cut short is noted for the stop line. On every way out the
// probe's writes are sealed (stopseal.go, fault KF-0509): a recorder that was left, or one whose
// channel stays open, starts no write after the stop has returned.
func (dm *daemon) stopMeasure(until clock.Mono) {
	ms := dm.measure
	if ms == nil {
		return
	}
	defer dm.seal.set()
	ms.cancel()
	if !dm.waitFor(ms.engDone, dm.left(until, engineStopBound)) {
		dm.cutShort(cutProbe)
		return // the engine may still emit: the channel stays open
	}
	if dm.outage != nil {
		dm.outage.flush() // the engine is over: nothing feeds the detector any more
	}
	close(ms.results)
	if !dm.waitFor(ms.recDone, dm.left(until, measureStopBound)) {
		dm.cutShort(cutRecorder)
	}
}

// waitFor waits for done on the daemon's clock, at most d.
func (dm *daemon) waitFor(done <-chan struct{}, d time.Duration) bool {
	select {
	case <-done: // already over: a share of zero still sees it
		return true
	default:
	}
	timer := dm.clock.NewTimer(d)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C():
		return false
	}
}
