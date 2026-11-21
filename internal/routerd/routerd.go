// Package routerd is the body of "nmbd --daemon" in the router profile (package RT-1043b1, brief
// RT-1043b sections 3.1, 3.4, 3.6 and 3.7): open the run folder through checked handles, take
// its lock, write the run markers, then one timer loop on the monotonic clock until SIGTERM or
// SIGINT, and a clean stop without a wait. It opens no network socket, starts no process and
// writes no file outside the run folder. Everything it needs is in Deps, so the tests run it
// in-process. Installing the seccomp filter and sandbox.Require are the caller's (cmd/nmbd);
// Run takes the proof Require gives and checks it before anything else, so there is no way
// into the body without the filter (second check of RT-1043b1, finding 1).
//
// Stand-ins for code their owners have not written (brief 13, B-4): the stdout sink of the log
// line (C-03b). The status path, the boot source and the clock-sync reader are RT-1043b2.
package routerd

import (
	"fmt"
	"io"
	"os"
	"syscall"
	"time"

	"nmb/internal/clock"
	"nmb/internal/redact"
	"nmb/internal/sandbox"
	"nmb/internal/statefile"
)

// Exit codes of Run (brief 3.1, 3.7; F-04c 3.7.2 for the panic code).
const (
	ExitOK      = 0
	ExitFailure = 1
	ExitPanic   = 70
)

const (
	// Component is the component code of F-04c 3.2.
	Component = "nmbd"
	// TickPeriod is the period of the one timer loop (brief 3.1 point 5).
	TickPeriod = 5 * time.Second
	// StopBound is the time a stop may take (brief 3.1 point 6); ujail kills after 5 s.
	StopBound = 2 * time.Second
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
	Clock  clock.Clock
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
	// sandbox is the state text of the proof (a code, written in sandbox_state). Run sets it;
	// a caller cannot.
	sandbox string
	// Scrubber masks every line; nil: a scrubber of profile log without needles.
	Scrubber *redact.Scrubber
	// ClockSynced reports the kernel's clock-sync state; nil or known false: lines carry
	// clock "unsynced" (brief 3.7). The reader is RT-1043b2's.
	ClockSynced func() (synced, known bool)
}

// daemon is one run.
type daemon struct {
	clock    clock.Clock
	dir      *statefile.Dir
	rule     statefile.FileRule
	log      *logger
	stopSig  <-chan os.Signal
	signals  <-chan os.Signal
	stderr   io.Writer
	pid      int
	sandbox  string
	started  clock.Mono
	marker   runMarker
	failures int64 // marker writes that failed (the daemon goes on, brief 3.7)
	ticks    int64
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
	d.sandbox = p.State().String()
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
func runBody(d Deps) (code int) {
	var log *logger
	defer func() {
		if r := recover(); r != nil {
			lastWords(log, d.Clock, d.Stderr, r)
			code = ExitPanic
		}
	}()
	scrub, err := d.prepare()
	if err != nil {
		refuse(d.Clock, d.Stderr, scrub, codeBadDeps, err.Error())
		return ExitFailure
	}
	dir, err := d.Folder.open()
	if err != nil {
		refuse(d.Clock, d.Stderr, scrub, refusalCode(err), refusalDetail(err))
		return ExitFailure
	}
	defer func() { _ = dir.Close() }()
	log = newLogger(d.Stdout, d.Clock, scrub, d.Pid, d.ClockSynced)
	dm := &daemon{clock: d.Clock, dir: dir, rule: d.Folder.fileRule(), log: log, stopSig: d.Stop, signals: d.Signals,
		stderr: d.Stderr, pid: d.Pid, sandbox: d.sandbox, started: d.Clock.Mono()}
	return dm.run()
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

// prepare checks the dependencies and gives the scrubber.
func (d Deps) prepare() (*redact.Scrubber, error) {
	if d.Clock == nil || d.Stdout == nil || d.Stop == nil || d.Pid <= 0 {
		return nil, fmt.Errorf("missing dependency")
	}
	if d.Scrubber != nil {
		return d.Scrubber, nil
	}
	scrub, err := redact.BuildScrubber(redact.ProfileLog, nil)
	if err != nil {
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
		case sig := <-dm.signals:
			dm.onSignal(sig)
		case <-ticker.C():
			// The status touch of RT-1043b2 goes here; this package only counts.
			dm.ticks++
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

// start writes the markers and the start lines (brief 3.1 point 4). The counters are written
// before the run marker (see startCounts).
func (dm *daemon) start() {
	if _, err := dm.dir.Sweep(); err != nil {
		dm.writeFailed("sweep", err)
	}
	boot := ""
	if stamp, ok := dm.clock.Boot(); ok {
		boot = stamp.Boot
	}
	prev, prevOK := readRun(dm.dir, dm.rule)
	old, oldOK := readStarts(dm.dir, dm.rule)
	dm.marker = runMarker{Format: runFormat, Boot: boot, Pid: int64(dm.pid), StartedTS: dm.clock.Wall().UnixMilli()}
	counts, counted := nextStarts(old, oldOK, prev, prevOK, dm.marker)
	if err := writeJSON(dm.dir, startsName, counts.file(), dm.rule); err != nil {
		dm.writeFailed("starts", err)
	}
	if err := writeJSON(dm.dir, runName, dm.marker, dm.rule); err != nil {
		dm.writeFailed("run", err)
		// The marker of an earlier run must not stand for this one: a clean stop written
		// there would be read as this run's if it is killed. Best effort; in a folder that
		// takes no change at all nothing can be recorded either way.
		_ = dm.dir.Remove(runName)
	}
	values := []kv{{"reason", restartReason(prev, prevOK, old, oldOK, boot)}}
	if counted {
		values = append(values, kv{"starts", counts.Starts}, kv{"unclean", counts.Unclean})
	}
	dm.log.emit(record{level: levelInfo, event: "component_start", msg: "daemon started", values: values})
	dm.log.emit(record{level: levelInfo, event: "sandbox_state", msg: "seccomp filter state",
		values: []kv{{"state", dm.sandbox}}})
}

// writeFailed: a marker that cannot be written is one line; the daemon goes on and does not
// try again (brief 3.7).
func (dm *daemon) writeFailed(file string, err error) {
	dm.failures++
	dm.log.emit(record{level: levelWarn, event: "run_write_failed", msg: "run folder write failed",
		values: []kv{{"file", file}, {"reason", string(statefile.ReasonOf(err))}}})
}

// stop rewrites the run marker as clean, then writes the stop line and waits for it for
// flushBound at most: the marker is on its place before anything can hold the stop up.
func (dm *daemon) stop() int {
	dm.marker.StoppedTS = dm.clock.Wall().UnixMilli()
	dm.marker.Stop = stopClean
	if err := writeJSON(dm.dir, runName, dm.marker, dm.rule); err != nil {
		dm.writeFailed("run", err)
	}
	values := []kv{{"uptime_s", int64(dm.clock.Mono().Sub(dm.started) / time.Second)}}
	if dm.failures > 0 {
		values = append(values, kv{"write_failures", dm.failures})
	}
	if n := dm.log.writeErrors(); n > 0 {
		values = append(values, kv{"log_write_errors", n})
	}
	dm.log.close(record{level: levelInfo, event: "component_stop", msg: "daemon stopped", values: values}, flushBound)
	return ExitOK
}
