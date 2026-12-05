//go:build !router

package maint

import (
	"bytes"
	"slices"
	"strconv"
	"strings"
)

// Crash traces of the other services (package LEFTOVERS-1 item 1). nmbd keeps its own trace
// (routerd crashfile.go); the other services' Go runtime writes a panic's trace to descriptor 2,
// which systemd puts in the journal. The helper is the one part that may read the journal: on
// each run (every hour, on each request and on a listed unit's failure, OnFailure=; and the
// crash scan alone every CrashScanEvery, nmb-crashscan.timer, package GAPS-LAST, because
// OnFailure= of a unit with Restart= fires only from systemd 254 on) it reads
// each unit of CrashUnits with a fixed argument list, `journalctl -u <unit> -o cat` from its own
// cursor file on, so each line is read once. When a line of systemd says the unit's main process
// ended with ExitPanic (a recovered panic) or ExitRuntime (the Go runtime's exit of an
// unrecovered panic or fatal error), the trace before it (from its "panic: " or "fatal error: "
// line, else the unit's last lines) is cut to CrashTraceMax, masked by the caller's scrubber and
// handed to nmbd as CrashImportName(unit) in nmbd's folder (0600, owned as the folder). nmbd adds
// it to its crash list and removes the file. Nothing of the trace is in the helper's status.

// Bounds and exit codes of the crash scan.
const (
	CrashTraceMax  = 16 << 10 // as nmbd's own trace (routerd crashMaxBytes)
	crashTailLines = 40       // lines kept when no trace start is found
	ExitPanic      = 70       // a service's recovered panic (routerd, bot)
	ExitRuntime    = 2        // the Go runtime's exit of a panic nobody recovered
	crashPrefix    = "crash-"
	crashSuffix    = ".trace"
	// CrashScanEvery is nmb-crashscan.timer's period: with nmbd's pickup (every 10 s) a crash
	// reaches the crash list within a minute (a test keeps the unit equal).
	CrashScanEvery = "30s"
)

// CrashUnits are the services whose crash traces are read: a fixed list, never a request's.
func CrashUnits() []string {
	return []string{"nmb-netd.service", "nmb-bot.service", "nmb-adblock.service", "nmb-wg.service",
		"nmb-ovpn.service", "nmb-proxy.service", "nmb-iperf3.service", "nmb-ookla.service",
		"nmb-ooni.service", "nmb-collector.service", "nmb-capture.service"}
}

// CrashUnitAllowed reports whether u is in CrashUnits.
func CrashUnitAllowed(u string) bool { return slices.Contains(CrashUnits(), u) }

// CrashImportName is the hand-over file of unit u in nmbd's folder.
func CrashImportName(u string) string {
	return crashPrefix + strings.TrimSuffix(u, ".service") + crashSuffix
}

// CrashSys is the machine side of the scan.
type CrashSys interface {
	// UnitLog is the unit's journal text since the last call (its cursor), bounded.
	UnitLog(unit string) ([]byte, error)
	// WriteCrash hands one trace to nmbd.
	WriteCrash(unit string, b []byte) error
}

// CrashScanner hands the traces of the listed units' crashes to nmbd. Scrub masks a trace (the
// redact package's log profile); nil: nothing is handed over.
type CrashScanner struct {
	Sys   CrashSys
	Scrub func([]byte) []byte
	// Lock serialises the scans of nmb-maint.service and nmb-crashscan.service on the cursor
	// files (nil: none); a scan that cannot take it reads nothing.
	Lock func() (unlock func(), err error)
	// Found are the units whose trace this run handed over, for the helper's journal line.
	Found []string
}

// Run reads each unit's new journal lines once.
func (c *CrashScanner) Run() {
	if c.Scrub == nil {
		return
	}
	if c.Lock != nil {
		unlock, err := c.Lock()
		if err != nil {
			return
		}
		defer unlock()
	}
	for _, u := range CrashUnits() {
		log, err := c.Sys.UnitLog(u)
		if err != nil {
			continue
		}
		trace := LastCrash(log, u)
		if len(trace) == 0 {
			continue
		}
		if c.Sys.WriteCrash(u, c.Scrub(trace)) == nil {
			c.Found = append(c.Found, u)
		}
	}
}

// LastCrash is the trace before the last line of systemd that says unit's main process exited
// with ExitPanic or ExitRuntime; nil when there is none.
func LastCrash(log []byte, unit string) []byte {
	lines := strings.Split(string(log), "\n")
	end := len(lines) - 1
	for end >= 0 && !crashExit(lines[end], unit) {
		end--
	}
	if end < 0 {
		return nil
	}
	from := end
	for from > 0 && !strings.HasPrefix(lines[from-1], unit+": ") {
		from--
	}
	start := max(from, end-crashTailLines)
	for i := end - 1; i >= from; i-- {
		if strings.HasPrefix(lines[i], "panic: ") || strings.HasPrefix(lines[i], "fatal error: ") {
			start = i
			break
		}
	}
	text := []byte(strings.Join(lines[start:end], "\n"))
	if len(text) == 0 {
		return nil
	}
	return cutAtLine(text, CrashTraceMax)
}

// crashExit: l is systemd's "Main process exited" line of unit with a crash's status.
func crashExit(l, unit string) bool {
	rest, ok := strings.CutPrefix(l, unit+": Main process exited, code=exited, status=")
	if !ok {
		return false
	}
	code, _, _ := strings.Cut(rest, "/")
	return code == strconv.Itoa(ExitPanic) || code == strconv.Itoa(ExitRuntime)
}

// cutAtLine is the head of b of at most n bytes, cut after a line end when it is longer.
func cutAtLine(b []byte, n int) []byte {
	if len(b) <= n {
		return b
	}
	b = b[:n]
	if i := bytes.LastIndexByte(b, '\n'); i > 0 {
		return b[:i]
	}
	return b
}
