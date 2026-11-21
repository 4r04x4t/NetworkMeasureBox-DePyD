package routerd

import (
	"os"
	"runtime/metrics"
	"strings"
)

// The daemon's own memory figures and the three router limits of the Go runtime, for the
// status record (brief RT-1043b 3.5, B-R08, B-R21). Read only; a figure that cannot be read is
// absent, never 0.

// The kernel's files of the process itself (proc(5)).
const (
	statmPath      = "/proc/self/statm"
	selfStatusPath = "/proc/self/status"
)

const (
	// maxStatusBytes bounds what is read of the status file (about 1.3 KiB on Linux 5.10).
	maxStatusBytes = 8 << 10
	vmDataKey      = "VmData:"
	bytesPerKB     = 1024
	// maxFigure is the largest whole number a strict JSON reader takes (2^53 - 1).
	maxFigure = 1<<53 - 1
)

// The runtime's own figures (runtime/metrics).
const (
	metricSys      = "/memory/classes/total:bytes"
	metricHeap     = "/memory/classes/heap/objects:bytes"
	metricProcs    = "/sched/gomaxprocs:threads"
	metricMemLimit = "/gc/gomemlimit:bytes"
	metricGC       = "/gc/gogc:percent"
)

// figure is a number that may be unknown.
type figure struct {
	n  int64
	ok bool
}

func known(n int64) figure { return figure{n: n, ok: n >= 0 && n <= maxFigure} }

// Memory is one reading. The zero value knows nothing.
type Memory struct {
	rssKB, vmDataKB, goSysKB, goHeapKB figure
	maxProcs, memLimitB, gcPercent     figure
}

// ReadMemory reads the figures of this process: its resident set and data segment from the
// kernel, the rest from the Go runtime.
func ReadMemory() Memory {
	m := readRuntime()
	if text, ok := readWhole(statmPath, maxProcBytes); ok {
		m.rssKB = statmRSS(text, int64(os.Getpagesize()))
	}
	if text, ok := readWhole(selfStatusPath, maxStatusBytes); ok {
		m.vmDataKB = statusKB(text, vmDataKey)
	}
	return m
}

// readRuntime reads the Go runtime's figures. A limit that is switched off (the runtime then
// reports its largest number) is absent.
func readRuntime() Memory {
	s := []metrics.Sample{{Name: metricSys}, {Name: metricHeap}, {Name: metricProcs}, {Name: metricMemLimit}, {Name: metricGC}}
	metrics.Read(s)
	return Memory{
		goSysKB:   scaled(s[0], bytesPerKB),
		goHeapKB:  scaled(s[1], bytesPerKB),
		maxProcs:  scaled(s[2], 1),
		memLimitB: scaled(s[3], 1),
		gcPercent: scaled(s[4], 1),
	}
}

// scaled is a whole-number sample divided by div; any other kind, or a number a strict JSON
// reader would refuse, is unknown.
func scaled(s metrics.Sample, div uint64) figure {
	if s.Value.Kind() != metrics.KindUint64 {
		return figure{}
	}
	v := s.Value.Uint64() / div
	if v > maxFigure {
		return figure{}
	}
	return known(int64(v)) // #nosec G115 -- at most 2^53 - 1, checked above
}

// statmRSS is the second field of statm (resident pages) in kB.
func statmRSS(text string, pageBytes int64) figure {
	field := nthField(text, 1)
	pages, ok := parseCount(field)
	if !ok || pageBytes <= 0 || pages > maxFigure/pageBytes {
		return figure{}
	}
	return known(pages * pageBytes / bytesPerKB)
}

// statusKB is the value of a "Key:   <n> kB" line of the status file.
func statusKB(text, key string) figure {
	for len(text) > 0 {
		line := text
		if i := strings.IndexByte(text, '\n'); i >= 0 {
			line, text = text[:i], text[i+1:]
		} else {
			text = ""
		}
		if len(line) < len(key) || line[:len(key)] != key {
			continue
		}
		if nthField(line[len(key):], 1) != "kB" {
			return figure{}
		}
		n, ok := parseCount(nthField(line[len(key):], 0))
		if !ok {
			return figure{}
		}
		return known(n)
	}
	return figure{}
}

// nthField is the n-th field of a line of fields parted by spaces, tabs or line feeds.
func nthField(s string, n int) string {
	i := 0
	for {
		for i < len(s) && blank(s[i]) {
			i++
		}
		start := i
		for i < len(s) && !blank(s[i]) {
			i++
		}
		if start == i {
			return ""
		}
		if n == 0 {
			return s[start:i]
		}
		n--
	}
}

func blank(c byte) bool { return c == ' ' || c == '\t' || c == '\n' }

// parseCount reads a whole number of at most 15 digits.
func parseCount(s string) (int64, bool) {
	if s == "" || len(s) > 15 {
		return 0, false
	}
	var n int64
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		n = n*10 + int64(s[i]-'0')
	}
	return n, true
}
