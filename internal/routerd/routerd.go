// Package routerd is the body of "nmbd --daemon" in the router profile (package RT-1043b1, brief
// RT-1043b sections 3.1, 3.4, 3.6 and 3.7): open the run folder through checked handles, take
// its lock, write the run markers, then one timer loop on the monotonic clock until SIGTERM or
// SIGINT, and a clean stop without a wait. It opens no network socket, starts no process and
// writes no file outside the run folder. Everything it needs is in Deps, so the tests run it
// in-process; the seccomp filter and sandbox.Require are the caller's (cmd/nmbd).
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
)

// Deps is everything the daemon body uses; nothing is read from globals.
type Deps struct {
	Clock   clock.Clock
	Folder  Folder
	Stdout  io.Writer        // the log sink: one JSON line per write
	Stderr  io.Writer        // the line of a refused start only
	Signals <-chan os.Signal // from Signals; a closed channel stops the daemon
	Pid     int
	// Sandbox is the state text of sandbox.Install (a code, written in sandbox_state).
	Sandbox string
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
	signals  <-chan os.Signal
	pid      int
	sandbox  string
	started  clock.Mono
	marker   runMarker
	failures int64 // marker writes that failed (the daemon goes on, brief 3.7)
	ticks    int64
}

// Run is the daemon: it returns the exit code when the daemon stopped or could not start.
func Run(d Deps) (code int) {
	scrub, err := d.prepare()
	if err != nil {
		refuse(d.Stderr, scrub, codeBadDeps, err.Error())
		return ExitFailure
	}
	dir, err := d.Folder.open()
	if err != nil {
		refuse(d.Stderr, scrub, refusalCode(err), refusalDetail(err))
		return ExitFailure
	}
	defer func() { _ = dir.Close() }()
	log := newLogger(d.Stdout, d.Clock, scrub, d.Pid, d.ClockSynced)
	defer func() {
		if r := recover(); r != nil {
			log.panicLine(r)
			code = ExitPanic
		}
	}()
	dm := &daemon{clock: d.Clock, dir: dir, rule: d.Folder.fileRule(), log: log, signals: d.Signals,
		pid: d.Pid, sandbox: d.Sandbox, started: d.Clock.Mono()}
	return dm.run()
}

// prepare checks the dependencies and gives the scrubber.
func (d Deps) prepare() (*redact.Scrubber, error) {
	if d.Clock == nil || d.Stdout == nil || d.Signals == nil || d.Pid <= 0 {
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

// refuse writes the one line of a refused start: codes only, scrubbed like every output.
func refuse(stderr io.Writer, scrub *redact.Scrubber, code, detail string) {
	if stderr == nil {
		return
	}
	line := "nmbd: " + code
	if detail != "" {
		line += ": " + detail
	}
	out := []byte(line)
	if scrub != nil {
		out = scrub.Scrub(nil, out)
	}
	_, _ = stderr.Write(append(out, '\n'))
}

// run is the life of the daemon after the folder is open and locked.
func (dm *daemon) run() int {
	dm.start()
	ticker := dm.clock.NewTicker(TickPeriod)
	defer ticker.Stop()
	for {
		select {
		case sig, ok := <-dm.signals:
			if !ok || dm.onSignal(sig) {
				return dm.stop()
			}
		case <-ticker.C():
			// The status touch of RT-1043b2 goes here; this package only counts.
			dm.ticks++
		}
	}
}

// onSignal reports whether the signal stops the daemon. SIGHUP is logged and ignored (reload
// comes with the configuration). SIGPIPE is taken so that a closed stdout pipe does not end
// the process, and gets no line: a line written into the broken pipe would raise it again.
func (dm *daemon) onSignal(sig os.Signal) bool {
	switch sig {
	case syscall.SIGTERM, syscall.SIGINT:
		return true
	case syscall.SIGPIPE:
		return false
	}
	dm.log.emit(record{level: levelInfo, event: "signal_ignored", msg: "signal ignored",
		values: []kv{{"signal", signalCode(sig)}}})
	return false
}

// signalCode is a signal as a code (never the platform's text).
func signalCode(sig os.Signal) string {
	if sig == syscall.SIGHUP {
		return "hup"
	}
	return "other"
}

// start writes the markers and the start lines (brief 3.1 point 4).
func (dm *daemon) start() {
	if _, err := dm.dir.Sweep(); err != nil {
		dm.writeFailed("sweep", err)
	}
	boot := ""
	if stamp, ok := dm.clock.Boot(); ok {
		boot = stamp.Boot
	}
	prev, prevOK := readRun(dm.dir, dm.rule)
	old, _ := readStarts(dm.dir, dm.rule)
	counts := nextStarts(old, prev, prevOK, boot)
	dm.marker = runMarker{Format: runFormat, Boot: boot, Pid: int64(dm.pid), StartedTS: dm.clock.Wall().UnixMilli()}
	if err := writeJSON(dm.dir, runName, dm.marker, dm.rule); err != nil {
		dm.writeFailed("run", err)
	}
	if err := writeJSON(dm.dir, startsName, counts, dm.rule); err != nil {
		dm.writeFailed("starts", err)
	}
	dm.log.emit(record{level: levelInfo, event: "component_start", msg: "daemon started",
		values: []kv{{"reason", restartReason(prev, prevOK, boot)}, {"starts", counts.Starts}, {"unclean", counts.Unclean}}})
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

// stop rewrites the run marker as clean and writes the stop line. It waits for nothing.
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
	dm.log.emit(record{level: levelInfo, event: "component_stop", msg: "daemon stopped", values: values})
	return ExitOK
}
