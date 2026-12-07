// Package routerd is the body of "nmbd --daemon" in the router profile (package RT-1043b1, brief
// RT-1043b sections 3.1, 3.4, 3.6 and 3.7): open the run folder through checked handles, take
// its lock, write the run markers, then one timer loop on the monotonic clock until SIGTERM or
// SIGINT, and a clean stop without a wait. It opens no network socket, starts no process and
// writes no file outside the run folder. Everything it needs is in Deps, so the tests run it
// in-process. Installing the seccomp filter and sandbox.Require are the caller's (cmd/nmbd);
// Run takes the proof Require gives and checks it before anything else, so there is no way
// into the body without the filter (second check of RT-1043b1, finding 1).
//
// Package RT-1043b2 adds the status path: the boot source (bootsrc.go), the clock-sync reader
// (clocksync.go), the status record and its server on the control socket (status.go, peers.go,
// notices.go, sockops.go) and the client behind "nmbd --status" (statuscli.go, statusprint.go),
// which is entered with the same proof through Status.
//
// Stand-ins for code their owners have not written (brief 13, B-4): the stdout sink of the log
// line (C-03b), the boot source and the clock-sync reader (N-17/P-10), the uid table (P-10).
package routerd

import (
	"fmt"
	"io"
	"os"
	"syscall"
	"time"

	"nmb/internal/buildinfo"
	"nmb/internal/clock"
	"nmb/internal/redact"
	"nmb/internal/sandbox"
	"nmb/internal/statefile"
	"nmb/internal/status"
)

// Exit codes of Run (brief 3.1, 3.7; F-04c 3.7.2 for the panic code).
const (
	ExitOK      = 0
	ExitFailure = 1
	ExitPanic   = 70
)

const (
	// TickPeriod is the period of the one timer loop (brief 3.1 point 5).
	TickPeriod = 5 * time.Second
	// StopBound is the time a stop may take (brief 3.1 point 6); ujail kills after 5 s.
	StopBound = 2 * time.Second
	// stopBudget is the share of StopBound the stop's own work may take (package DIAG-1): the
	// rest is for the return from Run and the exit of the process, which a starved guest slows.
	stopBudget = StopBound - 200*time.Millisecond
	// speedCloseBound is how long the stop waits for the speed store to close: its lock may be
	// held by a write to the stick.
	speedCloseBound = 300 * time.Millisecond
	// stopLineFloor is the least the stop line is waited for, even when a starved guest let the
	// budget run out before it (inside the 200 ms StopBound keeps beyond stopBudget).
	stopLineFloor = 100 * time.Millisecond
)

// Codes of the stderr lines of a refused start (brief 3.7).
const (
	codeRunDirRefused  = "run_dir_refused"
	codeAlreadyRunning = "already_running"
	codeBadDeps        = "internal_error"
	codePanic          = "panic"
)

// Deps is everything the daemon body uses; nothing is read from globals.
type Deps struct {
	// Clock is the daemon's clock. nil: the machine's clock on Boot, made inside the body, so
	// that the boot id file is read only behind the proof of the filter.
	Clock clock.Clock
	// Boot gives the machine's clock its boot facts (NewBootSource); nil: the boot is unknown.
	Boot   clock.BootSource
	Folder Folder
	Stdout io.Writer // the log sink: one JSON line per write
	// Stderr gets the line of a refused start and the fixed panic line, nothing else. Each
	// write to it is waited for for stderrBound at most (lastline.go).
	Stderr io.Writer
	// Stop carries the signals that stop the daemon (the first channel of Signals); a closed
	// channel stops it too. Nothing else is ever sent on it.
	Stop <-chan os.Signal
	// Signals carries the signals that do not stop it (the second channel of Signals); nil: none.
	Signals <-chan os.Signal
	Pid     int
	// sandbox is the state text of the proof (a code, written in sandbox_state), and
	// seccompDefault what the kernel answered to the proof's own question. Run sets them; a
	// caller cannot.
	sandbox, seccompDefault string
	// Scrubber masks every line; nil: a scrubber of profile log without needles.
	Scrubber *redact.Scrubber
	// buildScrubber replaces the building of that scrubber (the tests' seam for the slow part
	// of a start).
	buildScrubber func() (*redact.Scrubber, error)
	// ClockSynced reports the kernel's clock-sync state (ClockSynced); nil or not known: lines
	// carry clock "unsynced" (brief 3.7) and the record has no clock_synced.
	ClockSynced func() (synced, known bool)
	// ClockSyncSource names the source that says synchronised (ClockSyncSource: kernel, ntpd,
	// none) for the record's clock_sync_source; nil or "": left out.
	ClockSyncSource func() string
	// Profile is the build's profile as a code (details.profile); "": left out.
	Profile string
	// Peers is the profile's uid table of the control socket; a uid outside it calls nothing.
	Peers PeerTable
	// Build gives the build information for details.revision and commit_time; nil: left out.
	Build buildinfo.ReadFunc
	// Memory reads the daemon's memory figures (ReadMemory); nil: left out.
	Memory func() Memory
	// Speed wires the speed foundation of package SPD-1 (speed.go); zero: left out.
	Speed SpeedDeps
	// Redirect moves descriptor 2 onto the run folder's crash file once the folder is open and
	// locked (RedirectStderr; crashfile.go); nil: descriptor 2 is left alone and no crash file
	// is kept (tests that run many daemons in one process).
	Redirect Redirector
	// Probe is what the daemon measures (package M-01; measure.go); nil: nothing.
	Probe *ProbeConfig
	// Web wires the read-only web server (package RT-WEB-1; web.go); zero: none.
	Web WebDeps
	// Durable describes the profile's durable place (durable.go); zero: the router's USB stick.
	Durable Durable
}

// daemon is one run.
type daemon struct {
	daemonExtra
	clock   clock.Clock
	dir     *statefile.Dir
	rule    statefile.FileRule
	log     *logger
	stopSig <-chan os.Signal
	signals <-chan os.Signal
	stderr  io.Writer
	pid     int
	started clock.Mono
	marker  runMarker
	// ask is the speed-test request file's state (speedask.go).
	ask askPart
	// What count found and wrote: the counters (counted: the boot is known), the restart
	// reason, and the lines of marker writes that failed before there was a logger.
	counts   startCounts
	counted  bool
	reason   string
	pending  []record
	failures int64 // marker writes that failed (the daemon goes on, brief 3.7)
	ticks    int64
	// The status path (status.go) and what its record shows.
	status                  statusPath
	peers                   PeerTable
	sandbox, seccompDefault string
	profile                 string
	revision, commitTime    string
	memory                  func() Memory
	synced                  func() (synced, known bool)
	syncSource              func() string
	// crash is the run before's crash that this start found (crashfile.go); nil: none.
	crash *crashSeen
	// probe is the configuration of the measuring and measure the running probe (measure.go).
	probe   *ProbeConfig
	measure *measure
	// outage is the outage engine's share (outage.go); nil without a probe.
	outage *outageWatch
	// speed is the speed foundation (speed.go); speedDeps what wires it.
	speed     speedPart
	speedDeps SpeedDeps
	// web is the read-only web server (web.go); webDeps what wires it.
	web     webPart
	webDeps WebDeps
	// durable is the profile's durable place and durableSince since when (wall ms) each store
	// that needs it is without it (durable.go).
	durable      Durable
	durableSince [durableParts]int64
	// stopCut is the first part of the stop that did not end within its share ("": none).
	stopCut string
	seal    stopSeal // the probe's writes end at the stop (stopseal.go)
}

// Run is the daemon: it returns the exit code when the daemon stopped or could not start. Its
// first statement checks the proof that the seccomp filter is on (sandbox.Proof.Check: the
// zero value is refused, and the kernel is asked once); without it the body is not entered,
// nothing is opened, and the one line of RefuseStart goes to stderr. There is no other way
// into the body in a product build: runBody is called from here, and from RunUnfiltered,
// which exists only in a build with the tag nmbprobe (probe.go, the trace helper).
func Run(p sandbox.Proof, d Deps) int {
	if err := p.Check(); err != nil {
		return RefuseStart(d.Clock, d.Stderr, err)
	}
	d.sandbox, d.seccompDefault = p.State().String(), seccompDefaultErrno
	return runBody(d)
}

// RefuseStart writes the one line of a start refused for its sandbox state (brief 3.1 point
// 2), "nmbd: <reason>; refusing to start", and returns ExitFailure. The write is waited for
// for stderrBound at most. c may be nil.
func RefuseStart(c clock.Clock, stderr io.Writer, reason error) int {
	if reason != nil {
		say(c, stderr, []byte("nmbd: "+reason.Error()+"; refusing to start\n"))
	}
	return ExitFailure
}

// runBody is the daemon behind the proof. A panic anywhere in it, from the first statement
// on, is one line and ExitPanic.
//
// The order of a start (second check of RT-1043b1, finding 7): the run folder is opened and
// locked, and then the start is counted at once (count: starts.json and run.json), before
// the one slow step of a start, building the scrubber. A start that is killed while it
// prepares has then left its mark, and the start after it cannot read the clean marker of an
// older run as the last run's.
func runBody(d Deps) (code int) {
	var log *logger
	defer func() {
		if r := recover(); r != nil {
			lastWords(log, d.Clock, d.Stderr, r)
			code = ExitPanic
		}
	}()
	if d.Stdout == nil || d.Stop == nil || d.Pid <= 0 {
		refuse(d.Clock, d.Stderr, nil, codeBadDeps, "missing dependency")
		return ExitFailure
	}
	if d.Clock == nil {
		d.Clock = clock.New(d.Boot, nil)
	}
	tap := &crashTap{}
	dir, err := d.Folder.open(tap)
	if err != nil {
		scrub, _ := d.scrubber()
		refuse(d.Clock, d.Stderr, scrub, refusalCode(err), refusalDetail(err))
		return ExitFailure
	}
	defer func() { _ = dir.Close() }()
	dm := d.daemon(dir)
	defer dm.abandonServer()
	// First the crash file, so that a crash in anything after it leaves its trace in RAM and not
	// in the log (B4-R4); then the start is counted.
	// Stale temporary files go first: one left by a crash during the copy of a trace (16 KiB)
	// would leave no room for the next copy or a marker in the run folder's small tmpfs.
	dm.sweep()
	dm.catchCrashes(d.Redirect, tap)
	d.Stderr = dm.stderr
	dm.count()
	scrub, err := d.scrubber()
	if err != nil {
		refuse(d.Clock, d.Stderr, nil, codeBadDeps, err.Error())
		return ExitFailure
	}
	log = newLogger(d.Stdout, d.Clock, scrub, d.Pid, d.ClockSynced)
	dm.log = log
	return dm.run()
}

// daemon is the run on the open and locked folder, before it has a logger.
func (d Deps) daemon(dir *statefile.Dir) *daemon {
	dm := &daemon{clock: d.Clock, dir: dir, rule: d.Folder.fileRule(), stopSig: d.Stop, signals: d.Signals,
		stderr: d.Stderr, pid: d.Pid, started: d.Clock.Mono(), peers: d.Peers, sandbox: d.sandbox,
		seccompDefault: d.seccompDefault, profile: d.Profile, memory: d.Memory, synced: d.ClockSynced, syncSource: d.ClockSyncSource, probe: d.Probe,
		speedDeps: d.Speed, webDeps: d.Web, durable: d.Durable}
	dm.status.broken = make(chan struct{})
	dm.revision, dm.commitTime = buildFacts(d.Build)
	return dm
}

// lastWords reports a recovered panic: the scrubbed panic line of the logger, or, before there
// is a logger, when the logger itself panics and when the line could not be written (stdout
// takes nothing, the writer is gone), the fixed stderr line of codePanic, which carries nothing
// of the panic value. It never panics, and it returns within flushBound plus stderrBound
// whatever stdout and stderr do.
func lastWords(log *logger, c clock.Clock, stderr io.Writer, value any) {
	defer func() {
		if recover() != nil {
			panicCode(c, stderr)
		}
	}()
	if log == nil || !log.panicLine(value) {
		panicCode(c, stderr)
	}
}

// panicCode writes the fixed line; a stderr that panics is the end of what can be said.
func panicCode(c clock.Clock, stderr io.Writer) {
	defer func() { _ = recover() }()
	refuse(c, stderr, nil, codePanic, "")
}

// scrubber gives the scrubber of the lines: the one handed in, or one of profile log without
// needles, which is the slow step of a start.
func (d Deps) scrubber() (*redact.Scrubber, error) {
	if d.Scrubber != nil {
		return d.Scrubber, nil
	}
	build := d.buildScrubber
	if build == nil {
		build = func() (*redact.Scrubber, error) { return redact.BuildScrubber(redact.ProfileLog, nil) }
	}
	scrub, err := build()
	if err != nil || scrub == nil {
		return nil, fmt.Errorf("scrubber not built")
	}
	return scrub, nil
}

// refuse writes the one line of a refused start: codes only, scrubbed like every output, and
// waited for for stderrBound at most.
func refuse(c clock.Clock, stderr io.Writer, scrub *redact.Scrubber, code, detail string) {
	line := "nmbd: " + code
	if detail != "" {
		line += ": " + detail
	}
	out := []byte(line)
	if scrub != nil {
		out = scrub.Scrub(nil, out)
	}
	say(c, stderr, append(out, '\n'))
}

// run is the life of the daemon after the folder is open and locked. Nothing in the loop
// waits for anything but its select: the log lines go to a queue (sink.go), so a stop signal
// is taken at once whatever stdout does, and the stop itself is bounded by flushBound.
func (dm *daemon) run() int {
	dm.start()
	ticker := dm.clock.NewTicker(TickPeriod)
	defer ticker.Stop()
	for {
		select {
		case <-dm.stopSig:
			return dm.stop()
		case <-dm.log.sink.broken:
			// The writer of the lines is gone; nothing more can be logged.
			panicCode(dm.clock, dm.stderr)
			return ExitPanic
		case <-dm.status.broken:
			// A goroutine of the status server panicked.
			panicCode(dm.clock, dm.stderr)
			return ExitPanic
		case <-dm.measureBroken():
			// A goroutine of the probe panicked.
			panicCode(dm.clock, dm.stderr)
			return ExitPanic
		case <-dm.outageWake():
			// an outage began or ended: its line now, and the record with it
			dm.outageLog()
			if dm.status.dirty {
				dm.publish("")
			}
		case sig := <-dm.signals:
			dm.onSignal(sig)
		case <-ticker.C():
			dm.ticks++
			dm.onTick()
			dm.speedTick()
			dm.askTick()
			dm.webTick()
		}
	}
}

// onSignal handles a signal that does not stop the daemon. SIGHUP is logged and ignored (reload
// comes with the configuration). SIGPIPE is taken so that a closed stdout pipe does not end
// the process, and gets no line: a line written into the broken pipe would raise it again.
func (dm *daemon) onSignal(sig os.Signal) {
	if sig == syscall.SIGPIPE {
		return
	}
	dm.log.emit(record{level: levelInfo, event: "signal_ignored", msg: "signal ignored",
		values: []kv{{"signal", signalCode(sig)}}})
}

// signalCode is a signal as a code (never the platform's text).
func signalCode(sig os.Signal) string {
	if sig == syscall.SIGHUP {
		return "hup"
	}
	return "other"
}

// count is the first thing a start does with its folder (brief 3.1 point 4): it reads the
// markers of the run before, writes this start's counters and then its run marker (see
// startCounts for the order); the stale temporary files were swept just before. There is no logger yet: the
// line of a write that failed is kept for start.
func (dm *daemon) count() {
	boot := ""
	if stamp, ok := dm.clock.Boot(); ok {
		boot = stamp.Boot
	}
	prev, prevOK := readRun(dm.dir, dm.rule)
	old, oldOK := readStarts(dm.dir, dm.rule)
	dm.marker = runMarker{Format: runFormat, Boot: boot, Pid: int64(dm.pid), StartedTS: dm.clock.Wall().UnixMilli()}
	dm.counts, dm.counted = nextStarts(old, oldOK, prev, prevOK, dm.marker)
	dm.reason = restartReason(prev, prevOK, old, oldOK, boot)
	if err := writeJSON(dm.dir, startsName, dm.counts.file(), dm.rule); err != nil {
		dm.writeFailed("starts", err)
	}
	if err := writeJSON(dm.dir, runName, dm.marker, dm.rule); err != nil {
		dm.writeFailed("run", err)
		// The marker of an earlier run must not stand for this one: a clean stop written
		// there would be read as this run's if it is killed. Best effort; in a folder that
		// takes no change at all nothing can be recorded either way.
		_ = dm.dir.Remove(runName)
	}
}

// sweep removes stale temporary files of earlier runs (statefile's Sweep), before anything of
// this start is written.
func (dm *daemon) sweep() {
	if _, err := dm.dir.Sweep(); err != nil {
		dm.writeFailed("sweep", err)
	}
}

// start writes the lines of the start (brief 3.1 point 4) and brings the status path up.
func (dm *daemon) start() {
	for _, r := range dm.pending {
		dm.log.emit(r)
	}
	dm.pending = nil
	if dm.crash != nil {
		dm.log.crashLine(dm.crash)
	}
	values := []kv{{"reason", dm.reason}}
	if dm.counted {
		values = append(values, kv{"starts", dm.counts.Starts}, kv{"unclean", dm.counts.Unclean})
	}
	dm.log.emit(record{level: levelInfo, event: "component_start", msg: "daemon started", values: values})
	dm.log.emit(record{level: levelInfo, event: "sandbox_state", msg: "seccomp filter state",
		values: []kv{{"state", dm.sandbox}}})
	if dm.probe != nil {
		// before the status server (its verb reads it) and before the runner (its schedule asks
		// it for the line state: package M-04b)
		dm.outage = dm.newOutage(dm.sealedProbe())
	}
	dm.openHistory() // general build: before the runner and the probe feed it (samples_general.go)
	dm.startSpeed(dm.speedDeps)
	dm.importFiles()                // general build: the one-time import of the file history
	web := dm.decideWeb(dm.webDeps) // before the status server: every record has the web member
	dm.startStatus()
	dm.startMeasureFed(dm.probe)
	if web {
		dm.startWeb(dm.webDeps)
	}
}

// writeFailed: a marker that cannot be written is one line and the error run_write_failed of
// the status record (state degraded); the daemon goes on and does not try again (brief 3.7).
func (dm *daemon) writeFailed(file string, err error) {
	dm.failures++
	if dm.status.writeFailedTS == 0 {
		dm.status.writeFailedTS, dm.status.dirty = dm.wallMs(), true
	}
	r := record{level: levelWarn, event: errRunWrite, msg: "run folder write failed",
		values: []kv{{"file", file}, {"reason", string(statefile.ReasonOf(err))}}}
	if dm.log == nil {
		dm.pending = append(dm.pending, r)
		return
	}
	dm.log.emit(r)
}

// stop (brief RT-1043b 3.1 point 6, package DIAG-1): it rewrites the run marker as clean first,
// before anything that can take time (even the record of the state stopping, whose details read
// the memory figures and the speed store under its lock), so that a stop cut short by the jail's
// kill on a starved guest still counts as clean. Then it publishes stopping and does the bounded
// work, each part inside what is left of stopBudget: the status server and the speed store are
// closed, the probe resolves its requests in flight and writes its last minute, and the stop line
// is waited for. flushBound is kept back from the probe's share, so the stop line keeps its room,
// and it gets stopLineFloor at least.
func (dm *daemon) stop() int {
	until := dm.clock.Mono().Add(stopBudget)
	dm.marker.StoppedTS = dm.clock.Wall().UnixMilli()
	dm.marker.Stop = stopClean
	if err := writeJSON(dm.dir, runName, dm.marker, dm.rule); err != nil {
		dm.writeFailed("run", err)
	}
	dm.publish(status.StateStopping)
	dm.stopWeb(until)
	dm.closeServer(dm.left(until, serverCloseBound))
	dm.stopSpeed(until)
	dm.stopMeasure(until.Add(-flushBound))
	dm.historyStop() // general build: final rollup and snapshot, beyond StopBound (samples_general.go)
	dm.outageLog()
	dm.flushNotices()
	values := []kv{{"uptime_s", int64(dm.clock.Mono().Sub(dm.started) / time.Second)}}
	if dm.failures > 0 {
		values = append(values, kv{"write_failures", dm.failures})
	}
	if n := dm.log.writeErrors(); n > 0 {
		values = append(values, kv{"log_write_errors", n})
	}
	if dm.status.closeTimeout {
		values = append(values, kv{"status_close_timeout", true})
	}
	if dm.stopCut != "" {
		values = append(values, kv{"stop_cut", dm.stopCut})
	}
	dm.log.close(record{level: levelInfo, event: "component_stop", msg: "daemon stopped", values: values},
		max(dm.left(until, flushBound), stopLineFloor))
	return ExitOK
}
