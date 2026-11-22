package routerd

import (
	"bytes"
	"io"
	"sync"
	"syscall"

	"nmb/internal/statefile"
)

// The crash trace in RAM (package RT-1043b4, brief docs/briefs/RT-1043b4.md, B4-R4, B4-R5).
//
// procd relays descriptor 2 to the system log one line per text line, so the Go runtime's text
// of a crash (a fatal error, an unrecovered panic, SIGABRT) was some 37 log lines per start of a
// crash loop. GOTRACEBACK cannot shorten a runtime throw, and procd has no "stderr to a file".
// So, right after the run folder is open and locked, the daemon keeps the old descriptor 2 for
// its own stderr lines and puts crash.txt of the run folder on descriptor 2: whatever the
// runtime writes there from then on lands in RAM, cut by the kernel at the init script's fsize
// (crashMaxBytes), inside the run folder's own small tmpfs. At the next start (procd respawns)
// a non-empty crash.txt is the run before's trace: it is copied to lastcrash.txt, one file
// overwritten each time, crash.txt is made empty again, and one line crash_trace says so.
//
// A crash before that point (the Go runtime's own start-up) still reaches the pipe: nothing in
// the process runs early enough to move it (brief RT-1043b4 section 3, the residual).

const (
	crashName     = "crash.txt"
	lastCrashName = "lastcrash.txt"
	// crashMaxBytes is the init script's fsize: the kernel cuts a longer trace (EFBIG; Go does
	// not act on SIGXFSZ nobody asked for), so a crash file is never larger.
	crashMaxBytes = 16 << 10
	// stderrFD is the descriptor the Go runtime writes its crash text to.
	stderrFD = 2
)

// Texts of the crash_trace line when the first line of the trace cannot be given.
const (
	crashFirstWithheld = "first line withheld: longer than the bound"
	eventCrashTrace    = "crash_trace"
)

// Redirector moves descriptor 2 onto fd and returns the writer of the daemon's own stderr
// lines (the old descriptor 2). RedirectStderr is the machine's; the tests give their own.
type Redirector func(fd int) (stderr io.Writer, err error)

// crashSeen is what a start found of the run before's crash.
type crashSeen struct {
	bytes  int64
	first  string // the trace's first line, raw (the logger scrubs it, then cuts it)
	reason string // why crash.txt could not be read; "" when it was
	copied bool   // the trace is in lastcrash.txt; false: it is still only in crash.txt
}

// crashTap notes the descriptor statefile opens for crash.txt to append to. statefile gives no
// descriptor out, and the folder's system calls are its documented seam (as socketOps is).
type crashTap struct {
	statefile.Ops
	mu sync.Mutex
	fd int
	ok bool
}

// Openat passes the call on and notes a descriptor of crash.txt opened for appending.
func (t *crashTap) Openat(dirfd int, name string, flags int, mode uint32) (int, error) {
	fd, err := t.Ops.Openat(dirfd, name, flags, mode)
	if err == nil && name == crashName && flags&syscall.O_APPEND != 0 {
		t.mu.Lock()
		t.fd, t.ok = fd, true
		t.mu.Unlock()
	}
	return fd, err
}

// take gives the noted descriptor once.
func (t *crashTap) take() (int, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	fd, ok := t.fd, t.ok
	t.ok = false
	return fd, ok
}

// crashRule is the rule of the two crash files: the folder's owner, at most crashMaxBytes.
func (dm *daemon) crashRule() statefile.FileRule {
	r := dm.rule
	r.MaxBytes = crashMaxBytes
	return r
}

// catchCrashes keeps the run before's trace and puts crash.txt on descriptor 2. Each step that
// fails is the folder's run_write_failed and leaves descriptor 2 as it was: a trace in the log
// is better than a trace lost. Without a redirector (tests that run many daemons in one
// process) nothing is done.
func (dm *daemon) catchCrashes(redirect Redirector, tap *crashTap) {
	if redirect == nil || tap == nil {
		return
	}
	if !dm.keepLastCrash() {
		return
	}
	if err := dm.dir.Remove(crashName); err != nil && statefile.ReasonOf(err) != statefile.ReasonMissing {
		dm.writeFailed("crash", err)
		return
	}
	app, err := dm.dir.OpenAppend(crashName, dm.crashRule())
	if err != nil {
		dm.writeFailed("crash", err)
		return
	}
	defer func() { _ = app.Close() }() // descriptor 2 is a copy of it and stays
	fd, ok := tap.take()
	if !ok {
		dm.writeFailed("crash", &statefile.Error{Op: "redirect", File: runLabel + "/" + crashName, Reason: statefile.ReasonIO})
		return
	}
	stderr, err := redirect(fd)
	if err != nil {
		dm.writeFailed("crash", &statefile.Error{Op: "redirect", File: runLabel + "/" + crashName, Reason: statefile.ReasonIO, Err: err})
		return
	}
	dm.stderr = stderr
}

// keepLastCrash reads crash.txt and, when it holds a trace, copies it to lastcrash.txt. It
// reports whether crash.txt may now be emptied: not when its trace could not be kept.
func (dm *daemon) keepLastCrash() bool {
	data, err := dm.dir.Read(crashName, dm.crashRule())
	switch reason := statefile.ReasonOf(err); {
	case err == nil && len(data) == 0, reason == statefile.ReasonMissing:
		return true
	case err != nil:
		// Not a file of ours or larger than the kernel lets it get: nothing to keep of it.
		dm.crash = &crashSeen{reason: string(reason)}
		return true
	}
	dm.crash = &crashSeen{bytes: int64(len(data)), first: firstLine(data)}
	// The older trace goes first: the copy then needs room for one trace, not two.
	if err := dm.dir.Remove(lastCrashName); err != nil && statefile.ReasonOf(err) != statefile.ReasonMissing {
		dm.writeFailed("lastcrash", err)
		return false
	}
	if err := dm.dir.WriteAtomic(lastCrashName, data, dm.crashRule()); err != nil {
		// The trace stays in crash.txt, and the next start reports it again (one line per
		// start, as the run_write_failed line of a full folder).
		dm.writeFailed("lastcrash", err)
		return false
	}
	dm.crash.copied = true
	return true
}

// firstLine is the first line of a trace, or the fixed text when it is longer than
// panicScanBytes: a line cut before it is scrubbed could end inside a secret (panictext.go).
func firstLine(data []byte) string {
	head := data[:min(len(data), panicScanBytes)]
	end := bytes.IndexByte(head, '\n')
	switch {
	case end >= 0:
		head = head[:end]
	case len(data) > panicScanBytes:
		return crashFirstWithheld
	}
	return string(bytes.TrimRight(head, "\r"))
}

// crashLine is the one line of the run before's crash (B4-R5): bytes of the trace and its
// first line, scrubbed before it is cut to maxPanicBytes.
func (l *logger) crashLine(c *crashSeen) {
	r := record{level: levelCrit, event: eventCrashTrace, msg: "the run before crashed; its trace is in lastcrash.txt"}
	if c.reason != "" {
		r.msg = "the run before left a crash file that cannot be read"
		r.values = []kv{{"reason", c.reason}}
		l.emit(r)
		return
	}
	r.values = []kv{{"bytes", c.bytes}, {"file", lastCrashName}}
	if !c.copied {
		r.msg = "a run before crashed; its trace could not be copied and is still in crash.txt"
		r.values[1].v = crashName
	}
	r.err = clip(l.scrubText(c.first), maxPanicBytes)
	l.emit(r)
}
