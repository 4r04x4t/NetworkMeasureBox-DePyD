package routerd

import (
	"math"
	"runtime/metrics"
	"testing"
)

// B-R08, B-R21: the figures of the kernel's two files, parsed; a line or a field that is not
// there or not a number is unknown, never 0.
func TestMemoryFigures(t *testing.T) {
	const page = 4096
	if got := statmRSS("5345 1213 409 1024 0 3210 0\n", page); got != known(1213*4) {
		t.Errorf("statm: %+v", got)
	}
	for name, text := range map[string]string{"empty": "", "one field": "5345\n", "letters": "5345 12x3 409\n",
		"negative": "5345 -3 409\n", "too long": "5345 1234567890123456 409\n"} {
		if got := statmRSS(text, page); got.ok {
			t.Errorf("statm %s: %+v, want unknown", name, got)
		}
	}
	if got := statmRSS("1 2 3\n", 0); got.ok {
		t.Errorf("no page size: %+v", got)
	}
	status := "Name:\tnmbd\nVmPeak:\t  720000 kB\nVmData:\t   14524 kB\nVmStk:\t     132 kB\nThreads:\t5\n"
	if got := statusKB(status, vmDataKey); got != known(14524) {
		t.Errorf("VmData: %+v", got)
	}
	for name, text := range map[string]string{
		"no such line":  "Name:\tnmbd\nVmStk:\t     132 kB\n",
		"another unit":  "VmData:\t   14524 MB\n",
		"no unit":       "VmData:\t   14524\n",
		"not a number":  "VmData:\t   lots kB\n",
		"key inside":    "XVmData:\t   14524 kB\n",
		"empty":         "",
		"no line feeds": "VmData:",
	} {
		if got := statusKB(text, vmDataKey); got.ok {
			t.Errorf("status %s: %+v, want unknown", name, got)
		}
	}
	if got := statusKB("VmData:\t 7 kB", vmDataKey); got != known(7) {
		t.Errorf("a last line without its line feed: %+v", got)
	}
}

// The Go runtime's own figures are there, and a limit that is switched off (the runtime then
// reports its largest number, which no strict JSON reader takes) is absent, not a huge number.
func TestRuntimeFigures(t *testing.T) {
	m := readRuntime()
	for name, f := range map[string]figure{"go_sys_kb": m.goSysKB, "go_heap_kb": m.goHeapKB, "gomaxprocs": m.maxProcs} {
		if !f.ok || f.n < 0 {
			t.Errorf("%s: %+v", name, f)
		}
	}
	if m.goSysKB.n == 0 || m.maxProcs.n == 0 {
		t.Errorf("runtime figures: %+v", m)
	}
	big := []metrics.Sample{{Name: metricMemLimit}}
	metrics.Read(big)
	if big[0].Value.Uint64() == math.MaxInt64 && m.memLimitB.ok {
		t.Errorf("no memory limit is set, and the reading is %+v", m.memLimitB)
	}
	var none metrics.Sample
	if got := scaled(none, 1); got.ok {
		t.Errorf("a sample of no kind: %+v", got)
	}
	for _, n := range []int64{-1, maxFigure + 1} {
		if known(n).ok {
			t.Errorf("known(%d) is known", n)
		}
	}
	if !known(0).ok || !known(maxFigure).ok {
		t.Error("0 and 2^53-1 are not known")
	}
	if (Memory{}).rssKB.ok {
		t.Error("the zero Memory knows something")
	}
}
