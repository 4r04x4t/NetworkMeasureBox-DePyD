package routerd

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/ipc"
	"nmb/internal/probe/engine"
	"nmb/internal/probe/outage"
	"nmb/internal/probe/result"
	"nmb/internal/statefile"
)

// The outage engine in the daemon (package M-02a, brief docs/briefs/M-02a.md R14-R22): the
// detector of internal/probe/outage is fed by the probe's results on the engine's goroutine,
// under a short lock and without an allocation; what a transition has to write goes to the
// recorder's goroutine over a bounded channel (the state file and the list file on the data
// stick, never in flash or in the run folder), and its log line to the daemon's loop, which is
// woken at once. The loop and the status server only read under the lock. Without a stick the
// open outage and the list are in memory only (outage_store "memory") and lost when nmbd stops.

const (
	// OutageThreshold is [probe] outage_loss_seconds' default (F-04a 3.5.6); the router build
	// reads no such key yet.
	OutageThreshold = 15 * time.Second
	// VerbOutages is the IPC verb of the outage list, for the root component only.
	VerbOutages = "probe.outages"
	// MaxOutageRows bounds the rows of one answer and the rows kept in memory.
	MaxOutageRows = 64
	// outageFileMax bounds one list file on the stick (the init script's fsize is 16 KiB).
	outageFileMax = 15 << 10
	// outageSaveEvery: the open outage's last proven loss is written this often at most.
	outageSaveEvery = time.Minute
	// outageJobs is the room for writes that wait for the recorder: a start that ends every
	// entry of a full state file, and some more.
	outageJobs    = outage.MaxEntries + 8
	outagePending = 8
	// Where the list and the open outage's state are kept (status codes, as the speed rows').
	outageUSB     = "usb"
	outageMemory  = "memory"
	dayMs         = 86_400_000
	outageGapTick = 3
	// outageWindowSpare is added to the requests of one echo timeout (a late loop, a tie).
	outageWindowSpare = 3
)

// OutageConfig is the outage engine's part of ProbeConfig. The engine runs whenever the probe
// does; the zero value decides with OutageThreshold and keeps everything in memory.
type OutageConfig struct {
	Threshold time.Duration
	// Roles are the targets' roles, in the order of ProbeConfig.Targets; nil: all public.
	Roles []outage.Role
	// Stick opens the data stick's folder when it is mounted (speedstore.Mount.Open); nil: none.
	Stick     func() (*statefile.Dir, error)
	StickRule statefile.FileRule
}

// outageJob is one write for the recorder: a list line, if any, and the state file, which is
// written as the state stands when the recorder comes to it (so a recorder that is behind never
// writes an older state over a newer one, and waiting state writes fold into one).
type outageJob struct {
	line  []byte
	month string // the list file's month, YYYYMM (UTC)
}

// outageWatch is the daemon's share of the engine.
type outageWatch struct {
	clk    clock.Clock
	synced func() (synced, known bool)
	cfg    OutageConfig
	wake   chan struct{}
	jobs   chan outageJob

	mu      sync.Mutex
	det     *outage.Detector
	rows    []outage.Row // the newest closed rows, oldest first
	nextID  int64
	last    outage.Row
	hasLast bool
	pending []outage.Event // for the loop's log lines
	saved   clock.Mono     // when the state was last queued
	// stateWaits: a job is queued that the recorder has not begun; it will write the state.
	stateWaits bool
	// The counters of the day: what the detector counted before the period began (base), when
	// it began (begin: the daemon's start, or the first result at or after dayEnd) and when it
	// ends (dayEnd: the next UTC midnight, worked out once, when the period begins, from the
	// wall clock of that moment), all on the monotonic clock. So a wall clock that steps never
	// starts the counts again; only the passing of dayEnd does.
	base          outage.Counts
	begin, dayEnd clock.Mono
	// inFlight is engine.OldestInFlight once the engine is made (the engine's goroutine only).
	inFlight func(target int) clock.Mono
	store    string // usbCode or outageMemory
	// usbCode is the code of the durable place: outageUSB, or the profile's (Durable).
	usbCode string
	// looked: the durable place was looked for at least once (before that, "memory" says nothing).
	looked bool
	failed uint64 // writes that failed or found no room
	// unwritten counts the rows that ended while no stick was mounted: they are in memory only.
	unwritten uint64
}

// newOutage makes the watch for a probe of n targets at interval.
func (dm *daemon) newOutage(cfg *ProbeConfig) *outageWatch {
	oc := cfg.Outage
	if oc.Threshold <= 0 {
		oc.Threshold = OutageThreshold
	}
	if oc.Roles == nil {
		oc.Roles = make([]outage.Role, len(cfg.Targets))
	}
	boot, bootOK := dm.clock.Boot()
	ow := &outageWatch{clk: dm.clock, synced: dm.synced, cfg: oc, wake: make(chan struct{}, 1), jobs: make(chan outageJob, outageJobs),
		nextID: 1, begin: dm.clock.Mono(), store: outageMemory, usbCode: dm.durable.placeCode(outageUSB)}
	ow.dayEnd = ow.begin.Add(untilMidnight(dm.clock.Wall().UnixMilli()))
	ow.det = outage.New(outage.Config{Roles: oc.Roles, Threshold: oc.Threshold, MaxGap: outageGapTick * cfg.Interval,
		RefMono: ow.begin, RefBoot: boot, BootOK: bootOK, InFlight: ow.oldestInFlight, Window: outageWindow(cfg.Interval)})
	if ow.det == nil || len(oc.Roles) != len(cfg.Targets) {
		return nil
	}
	return ow
}

// outageWindow is the most results of one target that can wait for an older request in flight:
// the requests of one echo timeout, and some (outage.Config.Window).
func outageWindow(interval time.Duration) int {
	if interval <= 0 {
		return 0
	}
	return int(min(engine.Timeout/interval+outageWindowSpare, outage.MaxWindow))
}

// untilMidnight is the time from the wall time wallMs to the next UTC midnight (a whole day at
// a midnight).
func untilMidnight(wallMs int64) time.Duration {
	return time.Duration(dayMs-(wallMs%dayMs+dayMs)%dayMs) * time.Millisecond
}

// oldestInFlight is the detector's question to the engine, asked while a result is fed.
func (ow *outageWatch) oldestInFlight(target int) clock.Mono {
	if ow.inFlight == nil {
		return clock.Mono{}
	}
	return ow.inFlight(target)
}

// feed is the engine's Result: it never blocks on anything but the short lock.
func (ow *outageWatch) feed(r result.Result) {
	ow.mu.Lock()
	// the period's midnight has passed: the counts start again, to the midnight after this result
	if !r.TxMono.Before(ow.dayEnd) {
		ow.base, ow.begin, ow.dayEnd = ow.det.Counts(), r.TxMono, r.TxMono.Add(untilMidnight(r.TxWallMs))
	}
	ev, ok := ow.det.Feed(r)
	if _, open := ow.det.Open(); !ok && open && r.TxMono.Sub(ow.saved) >= outageSaveEvery {
		ow.hand(outageJob{}, r.TxMono)
	}
	for ; ok; ev, ok = ow.det.More() { // one result can end an outage and open the next
		ow.take(ev, r.TxMono)
	}
	ow.mu.Unlock()
}

// take books a transition (ow.mu held): the list, the writes, the loop's line.
func (ow *outageWatch) take(ev outage.Event, now clock.Mono) {
	job := outageJob{}
	switch ev.Kind {
	case outage.Opened:
		if synced, known := ow.clockSynced(); !synced || !known {
			ow.det.SetClock(outage.ClockUnsynced)
			ev.Row.Clock = outage.ClockUnsynced
		}
	case outage.Closed:
		line, err := json.Marshal(&ev.Row)
		if err == nil {
			job.line, job.month = append(line, '\n'), time.UnixMilli(ev.Row.StartTS).UTC().Format("200601")
		}
		ev.Row.ID = ow.nextID
		ow.nextID++
		ow.last, ow.hasLast = ev.Row, true
		if ow.rows = append(ow.rows, ev.Row); len(ow.rows) > MaxOutageRows {
			ow.rows = append(ow.rows[:0], ow.rows[1:]...)
		}
	}
	ow.hand(job, now)
	if len(ow.pending) < outagePending {
		ow.pending = append(ow.pending, ev)
	}
	select {
	case ow.wake <- struct{}{}:
	default:
	}
}

func (ow *outageWatch) clockSynced() (bool, bool) {
	if ow.synced == nil {
		return false, false
	}
	return ow.synced()
}

// state is the state file's content now, for the recorder: from here on a new job is needed
// for a newer state.
func (ow *outageWatch) state() []byte {
	ow.mu.Lock()
	defer ow.mu.Unlock()
	ow.stateWaits = false
	var s outage.State
	if e, ok := ow.det.Entry(); ok {
		s.Outages = []outage.Entry{e}
	}
	return s.Encode()
}

// hand gives a write to the recorder (ow.mu held). A job without a line is not needed while
// another waits (that one writes the state as it then is); a job that finds no room is counted.
func (ow *outageWatch) hand(job outageJob, now clock.Mono) {
	ow.saved = now
	if job.line == nil && ow.stateWaits {
		return
	}
	select {
	case ow.jobs <- job:
		ow.stateWaits = true
	default:
		ow.failed++
	}
}

// flush queues the state once more, at the stop: the last proven loss of an outage that is open,
// and the row of one that has ended and was not handed over yet.
func (ow *outageWatch) flush() {
	ow.mu.Lock()
	defer ow.mu.Unlock()
	// what still waits for a request in flight is applied now: an outage whose end waited so
	// gets its row
	for ev, ok := ow.det.Flush(); ok; ev, ok = ow.det.Flush() {
		ow.take(ev, ow.clk.Mono())
	}
	if _, open := ow.det.Open(); open {
		ow.hand(outageJob{}, ow.clk.Mono())
	}
}

// fileRule is the stick's rule for a file of at most n bytes.
func (ow *outageWatch) fileRule(n int64) statefile.FileRule {
	r := ow.cfg.StickRule
	r.MaxBytes = n
	return r
}

// open opens the stick's folder; nil while there is none (the place is then memory).
func (ow *outageWatch) open() *statefile.Dir {
	var dir *statefile.Dir
	if ow.cfg.Stick != nil {
		dir, _ = ow.cfg.Stick()
	}
	ow.mu.Lock()
	defer ow.mu.Unlock()
	ow.store, ow.looked = outageMemory, true
	if dir != nil {
		ow.store = ow.usbCode
	}
	return dir
}

// write does one job on the recorder's goroutine: both files on the stick when it is mounted.
func (ow *outageWatch) write(job outageJob) {
	state := ow.state()
	dir := ow.open()
	if dir == nil {
		if job.line != nil {
			ow.mu.Lock()
			ow.unwritten++
			ow.mu.Unlock()
		}
		return
	}
	defer func() { _ = dir.Close() }()
	// the row first: a daemon that dies between the two writes finds the outage in the state
	// file again and ends it once more, which is better than a row that was never written
	bad := false
	if job.line != nil {
		res := appendFull
		for part := 1; part <= maxParts && res == appendFull; part++ {
			res = appendLines(dir, partFile("outages-"+job.month, part), outage.ListHeader, ow.fileRule(outageFileMax), job.line)
		}
		bad = res != appendDone
	}
	bad = dir.WriteAtomic(outage.StateName, state, ow.fileRule(outage.MaxStateBytes)) != nil || bad
	if bad {
		ow.mu.Lock()
		ow.failed++
		ow.mu.Unlock()
	}
}

// writeWaiting does the jobs that wait, at the stop.
func (ow *outageWatch) writeWaiting(jobs <-chan outageJob) {
	for {
		select {
		case j := <-jobs:
			ow.write(j)
		default:
			return
		}
	}
}

// load reads the state file of the run before, once, before the engine runs: what it holds is
// carried on or ended (outage.Resume). It returns the reason a file was refused, or "", and how
// many entries beside the one that counts the file held (nmbd writes one).
func (ow *outageWatch) load() (reason string, extra int) {
	dir := ow.open()
	if dir == nil {
		return "", 0
	}
	defer func() { _ = dir.Close() }()
	data, err := dir.Read(outage.StateName, ow.fileRule(outage.MaxStateBytes))
	if reason := statefile.ReasonOf(err); err != nil {
		if reason == statefile.ReasonMissing {
			return "", 0
		}
		return string(reason), 0
	}
	s, err := outage.ParseState(data)
	if err != nil {
		return string(statefile.ReasonBadJSON), 0
	}
	ow.mu.Lock()
	defer ow.mu.Unlock()
	ev, ok, extra := ow.det.Resume(s)
	if ok {
		ow.take(ev, ow.clk.Mono())
	}
	return "", extra
}

// startOutage reads the state before the engine starts, and logs what it found.
func (dm *daemon) startOutage() {
	ow := dm.outage
	if ow == nil {
		return
	}
	reason, extra := ow.load()
	if extra > 0 {
		reason = "extra_entries" // only the newest entry counted; the others are no rows
	}
	if reason != "" {
		dm.log.emit(record{level: levelWarn, event: "outage_state_refused", msg: "open outage state not read",
			values: []kv{{"reason", reason}, {"entries", int64(extra)}}})
	}
	dm.outageLog()
	if hand := dm.webDeps.Outages; hand != nil {
		hand(ow.readPage)
	}
}

// readPage is page with the open outage's id filled in (the id it gets when it closes), for
// readers outside the daemon; arguments out of range give an empty page.
func (ow *outageWatch) readPage(after int64, limit int) OutagePage {
	if after < 0 || limit < 1 || limit > MaxOutageRows {
		return OutagePage{Rows: []outage.Row{}}
	}
	ow.mu.Lock()
	defer ow.mu.Unlock()
	p := ow.pageLocked(after, limit)
	if p.Open != nil {
		p.Open.ID = ow.nextID
	}
	return p
}

// outageWake is the channel the loop watches; nil without the engine (never ready).
func (dm *daemon) outageWake() <-chan struct{} {
	if dm.outage == nil {
		return nil
	}
	return dm.outage.wake
}

// outageLog writes the lines of the transitions since the last call (the loop's).
func (dm *daemon) outageLog() {
	ow := dm.outage
	if ow == nil {
		return
	}
	ow.mu.Lock()
	evs := ow.pending
	ow.pending = nil
	ow.mu.Unlock()
	for _, ev := range evs {
		dm.log.emit(outageRecord(ev))
		dm.status.dirty = true
	}
}

// outageRecord is the log line of a transition: codes and numbers only.
func outageRecord(ev outage.Event) record {
	row := ev.Row
	values := []kv{{"start_ts", row.StartTS}, {"cause", row.Cause}}
	switch ev.Kind {
	case outage.Opened:
		return record{level: levelCrit, event: "outage_start", msg: "outage started",
			values: append(values, kv{"lost_timeout", row.LostTimeout}, kv{"lost_unsendable", row.LostUnsendable})}
	case outage.Resumed:
		return record{level: levelInfo, event: "outage_resumed", msg: "open outage carried over the restart", values: values}
	}
	values = append(values, kv{"end_ts", row.EndTS}, kv{"duration_ms", row.DurationMs}, kv{"duration_src", row.DurationSrc})
	if row.End != "" {
		values = append(values, kv{"end", row.End})
	}
	return record{level: levelInfo, event: "outage_end", msg: "outage ended", values: values}
}

// OutageArgs are the arguments of probe.outages.
type OutageArgs struct {
	AfterID int64 `json:"after_id"`
	Limit   int   `json:"limit"`
}

// OutagePage is its answer: closed rows oldest first, whether more follow, where the list and
// the open outage's state are kept, and, on the last page, the outage that is open.
type OutagePage struct {
	Store string       `json:"store"`
	Rows  []outage.Row `json:"rows"`
	More  bool         `json:"more"`
	Open  *outage.Row  `json:"open,omitempty"`
}

// page gives the rows with an id above after, limit at most.
func (ow *outageWatch) page(after int64, limit int) OutagePage {
	ow.mu.Lock()
	defer ow.mu.Unlock()
	return ow.pageLocked(after, limit)
}

// pageLocked is page with ow.mu held.
func (ow *outageWatch) pageLocked(after int64, limit int) OutagePage {
	p := OutagePage{Store: ow.store, Rows: []outage.Row{}}
	for _, row := range ow.rows {
		if row.ID <= after {
			continue
		}
		if len(p.Rows) == limit {
			p.More = true
			return p
		}
		p.Rows = append(p.Rows, row)
	}
	if row, open := ow.det.Open(); open {
		p.Open = &row
	}
	return p
}

// serve is the handler of probe.outages: arguments out of range are refused.
func (ow *outageWatch) serve(_ context.Context, req *ipc.Request) (any, error) {
	a := OutageArgs{Limit: MaxOutageRows}
	if len(req.Args) > 0 {
		if err := req.Decode(&a); err != nil {
			return nil, err
		}
	}
	if a.AfterID < 0 || a.Limit < 1 || a.Limit > MaxOutageRows {
		return nil, ipc.NewError(ipc.CodeInvalid, "after_id or limit out of range")
	}
	return ow.page(a.AfterID, a.Limit), nil
}

// outageVerbs is probe.outages, for the root component only (as speed.results).
func (dm *daemon) outageVerbs() []ipc.Verb {
	ow := dm.outage
	if ow == nil {
		return nil
	}
	return []ipc.Verb{{Spec: ipc.Spec{Name: VerbOutages, Callers: ipc.Callers{Components: []string{RootComponent}}},
		Handle: dm.status.guarded(ow.serve)}}
}
