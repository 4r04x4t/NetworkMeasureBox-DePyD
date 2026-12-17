//go:build !router

package fulld

import (
	"context"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/ipc"
	"nmb/internal/probe/outage"
	"nmb/internal/probe/result"
	"nmb/internal/routerd"
	"nmb/internal/speedstore"
	"nmb/internal/store"
	"nmb/internal/store/sqlite"
	"nmb/internal/web/api/boxinfo"
	"nmb/netd/link"
)

// The history sink of the general build (package S-02x, brief C-02 2.3 and 2.5): the probe's
// raw samples go into the store; the store computes the minute rows itself (Rollup). The engine
// never waits: a full queue drops the sample and counts it.
const (
	historyQueue = 4096             // samples between the engine and the writer: 8.5 min of 4 targets at 2 Hz
	historyFlush = 10 * time.Second // one AddSamples batch per flush (the probe's 10 s batch, REQ-AR-0024)
	historyRole  = "Public DNS"     // every default target is a public resolver (probeTargets)
	// historyOutages is the room for outage transitions between the engine and the writer.
	historyOutages = 64
)

// History feeds one open store from the probe.
type History struct {
	st  *sqlite.Store
	clk clock.Clock
	ids []int64 // store target id per probe target index
	// byAddr is the store target id of each probe target's address (the import's minute lines).
	byAddr map[netip.Addr]int64
	// files is the state folder the file history is imported from once (openHistory); "": none.
	files string
	// imports is the one-time import and the Wi-Fi sampler (wifisample.go); Close waits for them.
	imports sync.WaitGroup
	// conf is the settings file the report reads ([isp], [system]); reports the bot's reports.
	conf    ispConf
	mail    mailConf
	reports reportCache
	// key is the box's export key that signs the reports (brief R-03 B4); nil: unsigned.
	key *exportKey
	// rtt is the round trip the engine booked for each target's request just before its
	// Answered outcome (same goroutine, so no lock), keyed by its send time.
	rtt    []pendingRTT
	ch     chan store.Sample
	outs   chan outage.Event
	speeds chan speedstore.Row
	// open maps an open outage's start (wall ms) to its store id; the writer's goroutine only.
	open    map[int64]int64
	dropped atomic.Int64
	stop    chan struct{}
	done    chan struct{}
	once    sync.Once
	// db is the opened database the web readers read (openHistory); nil in tests over a store.
	db *sqlite.Store
	// bot is the bot settings file served as bot.settings (package BOTCONF); nil in tests.
	bot   *botConf
	upd   []ipc.Verb // package P-02
	botst []ipc.Verb // package BOTP: the bot's status summaries
	md    *diagLive  // package GAPS-4: the diagnostics Markdown for the bot; nil: none
	llm   *llmLive   // package LLMB: the AI summary for the bot's /ai and /llm; nil: none
	// closeStore closes the store after the last flush (openHistoryWith); nil: the caller's.
	closeStore func() error
	flushEvery time.Duration
}

// NewHistory makes sure every probe target has its row and starts the writer with the default flush interval.
func NewHistory(ctx context.Context, st *sqlite.Store, clk clock.Clock, targets []netip.Addr) (*History, error) {
	return newHistoryWithFlush(ctx, st, clk, targets, historyFlush)
}

func newHistoryWithFlush(ctx context.Context, st *sqlite.Store, clk clock.Clock, targets []netip.Addr, flush time.Duration) (*History, error) {
	if flush <= 0 {
		flush = historyFlush
	}
	h := &History{st: st, clk: clk, ch: make(chan store.Sample, historyQueue),
		outs: make(chan outage.Event, historyOutages), open: map[int64]int64{},
		speeds: make(chan speedstore.Row, historyOutages), flushEvery: flush,
		stop: make(chan struct{}), done: make(chan struct{}), byAddr: map[netip.Addr]int64{}}
	for _, a := range targets {
		r, err := st.EnsureTarget(ctx, a.String(), a.String(), historyRole)
		if err != nil {
			return nil, err
		}
		h.ids = append(h.ids, r.ID)
		h.byAddr[a] = r.ID
	}
	h.rtt = make([]pendingRTT, len(h.ids))
	if err := h.loadOpen(ctx); err != nil {
		return nil, err
	}
	t := h.clk.NewTicker(flush)
	go h.run(t)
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

func (h *History) run(t clock.Ticker) {
	defer close(h.done)
	defer t.Stop()
	for {
		select {
		case <-h.stop:
			h.flush()
			h.drainOutages()
			h.drainSpeeds()
			return
		case ev := <-h.outs:
			h.flush() // the samples before a transition are stored first
			h.outage(ev)
		case r := <-h.speeds:
			h.speed(r)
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
		h.imports.Wait()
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

// selectHistoryProfile maps system.memory_profile and installed RAM to a sqlite.Profile.
// Explicit low, standard, and performance names are honoured; auto (or empty/unknown) picks
// low up to link.LowMemory (512 MiB) and standard above it.
func selectHistoryProfile(setting string, ramBytes uint64) sqlite.Profile {
	v := strings.ToLower(strings.TrimSpace(setting))
	if p, ok := sqlite.Profiles[v]; ok {
		return p
	}
	return sqlite.Profiles[link.MemoryProfile(v, ramBytes)]
}

// historyProfile resolves system.memory_profile from box settings (overriding nmb.conf) and
// installed RAM (/proc/meminfo).
func (p Places) historyProfile() sqlite.Profile {
	var setting string
	if v, code := speedconf.SectionValues(p.speedconfSource(), "system", []string{"memory_profile"}); code == "" {
		setting = v["memory_profile"]
	}
	if m := (boxConf{p}).stored(); m["system.memory_profile"] != "" {
		setting = m["system.memory_profile"]
	}
	var ram uint64
	if total, _ := boxinfo.System().Memory(); total != nil && *total > 0 {
		ram = uint64(*total)
	}
	return selectHistoryProfile(setting, ram)
}

// openHistoryWith opens the store in its two folders and the probe's sink on it (ProbeConfig.History).
// The run folder is made 0750 by the unit like the daemon's own; the store wants no group access,
// so the daemon, its owner, takes the group bits away first.
func (p Places) openHistoryWith(clk clock.Clock, targets []netip.Addr, flush time.Duration) (routerd.HistorySink, error) {
	run := filepath.Join(p.RunRoot, historyFolder)
	if err := restrictFolder(run); err != nil {
		return nil, err
	}
	st, err := sqlite.Open(sqlite.Options{Dir: run, PersistDir: filepath.Join(p.StateRoot, historyFolder),
		Profile: p.historyProfile(), Clock: clk, Synced: syncedNow, Owner: boxConf{p}.retention})
	if err != nil {
		return nil, err
	}
	h, err := newHistoryWithFlush(context.Background(), st, clk, targets, flush)
	if err != nil {
		_ = st.Close()
		return nil, err
	}
	h.closeStore, h.db, h.files = st.Close, st, filepath.Join(p.StateRoot, folderName)
	h.conf = ispConf{src: p.speedconfSource(), box: boxConf{p}}
	h.mail = mailConf{p}
	h.importStaged(filepath.Join(p.StateRoot, historyFolder)) // package C-02c
	h.bot = &botConf{p}                                       // package BOTCONF
	h.key = p.exportKey()                                     // brief R-03 B4
	h.upd = p.updateVerbs(clk)                                // package P-02
	h.botst = append(p.realBotStatusReads(clk).verbs(), p.realBotActions(clk, st).verbs()...)
	h.botst = append(h.botst, p.realBotHeal(clk.Wall).verbs()...) // package HEAL
	h.md = p.md                                                   // package GAPS-4: the bot's /diag
	h.llm = p.llm                                                 // package LLMB: the bot's /ai and /llm
	h.startWifi(netdDial)                                         // brief N-07a
	return h, nil
}

// syncedNow is the kernel's clock-sync state; not known counts as not synchronised, so
// retention deletes nothing by age (brief C-02 2.6).
func syncedNow() bool {
	s, known := routerd.ClockSynced()
	return s && known
}

// restrictFolder sets 0700 on the folder through its descriptor (fchmod, no path call).
func restrictFolder(dir string) error {
	f, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0) // #nosec G304 -- the unit's folder under RunRoot, no link followed
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Chmod(0o700)
}

// Outage is the outage engine's transition (routerd.HistorySink); it never blocks: a full queue
// drops it and counts it.
func (h *History) Outage(ev outage.Event) {
	select {
	case h.outs <- ev:
	default:
		h.dropped.Add(1)
	}
}

// loadOpen finds the outages left open by the run before (a restart: the engine resumes them).
func (h *History) loadOpen(ctx context.Context) error {
	var after store.Cursor
	for {
		p, err := h.st.OpenOutages(ctx, after, store.MaxPage)
		if err != nil {
			return err
		}
		for _, o := range p.Rows {
			h.open[store.MS(o.Start)] = o.ID
		}
		if p.Next == "" {
			return nil
		}
		after = p.Next
	}
}

func (h *History) drainOutages() {
	for {
		select {
		case ev := <-h.outs:
			h.outage(ev)
		default:
			return
		}
	}
}

// outage stores one transition: an opened or resumed outage gets its row once (a resumed one
// keeps the row of the run before); a closed one ends it, opening it first when its start was
// before the history existed. A setup the probe does not know stays unknown (NULL).
func (h *History) outage(ev outage.Event) {
	ctx := context.Background()
	r := ev.Row
	start := time.UnixMilli(r.StartTS).UTC()
	id, ok := h.open[r.StartTS]
	if !ok {
		var err error
		if id, err = h.st.OpenOutage(ctx, start, r.Cause, store.Setup{}); err != nil {
			h.dropped.Add(1)
			return
		}
		h.open[r.StartTS] = id
	}
	if ev.Kind != outage.Closed || r.EndTS == 0 {
		return
	}
	src := r.DurationSrc
	if src == "" {
		src = outage.SrcWall
	}
	if err := h.st.CloseOutage(ctx, id, start, store.Some(r.Cause), time.UnixMilli(r.EndTS).UTC(), r.DurationMs, src); err != nil {
		h.dropped.Add(1)
	}
	delete(h.open, r.StartTS)
}

// Speed is the result store's accepted row (routerd.HistorySink); it never blocks.
func (h *History) Speed(r speedstore.Row) {
	select {
	case h.speeds <- r:
	default:
		h.dropped.Add(1)
	}
}

func (h *History) speed(r speedstore.Row) {
	if _, err := h.st.AddSpeedtest(context.Background(), speedRow(r)); err != nil {
		h.dropped.Add(1)
	}
}

func (h *History) drainSpeeds() {
	for {
		select {
		case r := <-h.speeds:
			h.speed(r)
		default:
			return
		}
	}
}
