package routerd

import (
	"bytes"
	"context"
	"math"
	"net"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"syscall"
	"testing"

	"nmb/internal/ipc"
	"nmb/internal/testbed/tier"
)

// The memory of status calls (package RT-1043b6): the real daemon in the bed, its loop idle (a
// hand-fired ticker that is never fired), the router limits of the Go runtime, and a raw client
// that allocates next to nothing and uses neither internal/ipc nor internal/status, so the
// server's share can be told from the client's by the heap profile's stacks.

// statusRequest is one status.get frame as the client sends it.
const statusRequest = `{"v":1,"id":1,"verb":"status.get","args":{}}` + "\n"

// callBed is an idle daemon and a reusable answer buffer.
type callBed struct {
	r    *tickRun
	sock string
	buf  []byte
	hung context.Context
}

// routerLimits sets GOMAXPROCS 1, GOGC 50 and the 5 MiB soft limit for the test and puts the
// old values back at its end.
func routerLimits(t *testing.T, memLimit int64) {
	procs := runtime.GOMAXPROCS(1)
	gc := debug.SetGCPercent(50)
	limit := debug.SetMemoryLimit(memLimit)
	t.Cleanup(func() {
		runtime.GOMAXPROCS(procs)
		debug.SetGCPercent(gc)
		debug.SetMemoryLimit(limit)
	})
}

func startCallBed(t *testing.T) *callBed {
	t.Helper()
	r := startTickRun(t)
	t.Cleanup(func() {
		if code := r.b.stop(r.done, syscall.SIGTERM); code != ExitOK {
			t.Errorf("exit %d", code)
		}
	})
	return &callBed{r: r, sock: filepath.Join(r.b.dir, ipc.SocketName), buf: make([]byte, ipc.DefaultMaxFrame),
		hung: tier.RealDeadline(t, hangLimit)}
}

// call makes one status call and checks that it was answered ok.
func (c *callBed) call(t *testing.T) {
	t.Helper()
	conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: c.sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	// a hung call: the bed's one real deadline fails the test and closes the connection (one
	// RealDeadline per call would leave a goroutine per call until the test ends)
	stop := context.AfterFunc(c.hung, func() { _ = conn.Close() })
	defer stop()
	if _, err := conn.Write([]byte(statusRequest)); err != nil {
		t.Fatal(err)
	}
	n := 0
	for n == 0 || c.buf[n-1] != '\n' {
		m, err := conn.Read(c.buf[n:])
		if err != nil {
			t.Fatalf("answer after %d bytes: %v", n, err)
		}
		n += m
	}
	if !bytes.Contains(c.buf[:n], []byte(`"ok":true`)) {
		t.Fatalf("answer %q", c.buf[:n])
	}
}

func (c *callBed) calls(t *testing.T, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		c.call(t)
	}
}

// heapAfterGC is HeapAlloc after two full collections (the second sweeps what the first freed).
func heapAfterGC() uint64 {
	runtime.GC()
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc
}

// serverAlloc sums the heap profile's allocations whose stack has a frame of the server
// (internal/ipc, internal/status): bytes and objects since the profile rate was set. The
// profile is as of the last completed GC; the caller collects first.
func serverAlloc() (bytesN, objects int64) {
	n, _ := runtime.MemProfile(nil, true)
	recs := make([]runtime.MemProfileRecord, n+64)
	n, ok := runtime.MemProfile(recs, true)
	if !ok {
		return -1, -1
	}
	for _, r := range recs[:n] {
		if serverStack(r.Stack()) {
			bytesN += r.AllocBytes
			objects += r.AllocObjects
		}
	}
	return bytesN, objects
}

func serverStack(pcs []uintptr) bool {
	frames := runtime.CallersFrames(pcs)
	for {
		f, more := frames.Next()
		if strings.HasPrefix(f.Function, "nmb/internal/ipc.") || strings.HasPrefix(f.Function, "nmb/internal/status.") {
			return true
		}
		if !more {
			return false
		}
	}
}

// heapCase is one run of TestStatusCallsLeaveNoHeap: the memory limit, the cumulative call counts
// at which the figures are logged, the count after which the heap is the base, and how far the
// heap after GC may be above the base after the last count.
type heapCase struct {
	name  string
	limit int64
	steps []int
	base  int
	flat  uint64
}

// heapCases: without a memory limit the leak proof, 1,000 calls after the base within 64 KiB
// (about 65 B a call). With the 5 MiB limit this test process is above the limit and the GC runs
// several times per call: under qemu-aarch64-static at a load of 15 about 0.4 s a call (int/2
// gate, run C: the 2-minute deadline passed between 100 and 1,000 calls, the heap flat). That
// case makes 60 calls after the base, within 16 KiB (about 270 B a call), on every architecture
// alike; a connection kept per call (about 630 B) fails both cases.
var heapCases = []heapCase{
	{name: "gogc-50", limit: math.MaxInt64, steps: []int{1, 10, 100, 1000, 1100}, base: 100, flat: 64 << 10},
	{name: "gogc-50-limit-5MiB", limit: 5 << 20, steps: []int{1, 10, 20, 80}, base: 20, flat: 16 << 10},
}

// B6-R1, B6-R3: the heap after a forced GC does not grow with status calls: what a call allocates
// is garbage at its end. Run with GOGC 50 and no memory limit, and with the router's 5 MiB limit
// (the case of a daemon at its limit). The figures at each step (cumulative) are logged for the
// notes.
func TestStatusCallsLeaveNoHeap(t *testing.T) {
	for _, c := range heapCases {
		t.Run(c.name, func(t *testing.T) { callsLeaveNoHeap(t, c) })
	}
}

func callsLeaveNoHeap(t *testing.T, hc heapCase) {
	routerLimits(t, hc.limit)
	c := startCallBed(t)
	done := 0
	t.Logf("before any call: heap after GC %d B", heapAfterGC())
	t.Logf("%5s | %9s %9s %9s %9s %9s %9s %5s | %9s %9s", "N", "HeapAlloc", "HeapInuse", "HeapSys", "Released", "StackSys",
		"Sys", "NumGC", "GC:Alloc", "GC:Inuse")
	var base, late uint64
	for _, n := range hc.steps {
		c.calls(t, n-done)
		done = n
		var m, g runtime.MemStats
		runtime.ReadMemStats(&m)
		live := heapAfterGC()
		runtime.ReadMemStats(&g)
		t.Logf("%5d | %9d %9d %9d %9d %9d %9d %5d | %9d %9d", n, m.HeapAlloc, m.HeapInuse, m.HeapSys, m.HeapReleased,
			m.StackSys, m.Sys, m.NumGC, live, g.HeapInuse)
		if n == hc.base {
			base = live
		}
		late = live
	}
	// late is the last step's figure, taken while the bed (and its 64 KiB answer buffer) is
	// still in use: a figure taken after the loop missed that buffer, which the compiler
	// treats as dead there, and so hid 64 KiB of growth (found in the int/2 follow-up)
	calls := done - hc.base
	if late > base+hc.flat {
		t.Errorf("heap after GC grew from %d B after %d calls to %d B after %d (more than %d: %d B a call)",
			base, hc.base, late, done, hc.flat, hc.flat/uint64(calls)) // #nosec G115 -- calls > 0: steps done after the base
	}
}

// serverBytesPerCall is the bound of B6-R2: what the server side allocates for one status
// call, connection included (notes 3: 12.9 kB on amd64 before the frame readers were pooled,
// 8.6 kB after).
const serverBytesPerCall = 10 << 10

// B6-R2: bytes and objects the server allocates per status call, from the heap profile.
func TestStatusCallAllocBound(t *testing.T) {
	tier.Need(t, tier.Unit)
	const n = 200
	if raceEnabled {
		t.Skip("the race detector drops pooled items on purpose and adds its own allocations")
	}
	routerLimits(t, math.MaxInt64)
	old := runtime.MemProfileRate
	runtime.MemProfileRate = 1
	t.Cleanup(func() { runtime.MemProfileRate = old })
	c := startCallBed(t)
	c.calls(t, 20) // warm: the first calls grow maps and pools once
	runtime.GC()
	b0, o0 := serverAlloc()
	var m0 runtime.MemStats
	runtime.ReadMemStats(&m0)
	c.calls(t, n)
	var m1 runtime.MemStats
	runtime.ReadMemStats(&m1)
	runtime.GC()
	b1, o1 := serverAlloc()
	if b0 < 0 || b1 < 0 {
		t.Fatal("the heap profile could not be read")
	}
	per := (b1 - b0) / n
	t.Logf("server per call: %d B in %d objects; whole process per call: %d B in %d objects",
		per, (o1-o0)/n, (m1.TotalAlloc-m0.TotalAlloc)/n, (m1.Mallocs-m0.Mallocs)/n)
	if per > serverBytesPerCall {
		t.Errorf("the server allocates %d B per status call, more than %d", per, serverBytesPerCall)
	}
}
