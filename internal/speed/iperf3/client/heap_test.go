package client

import (
	"math/rand/v2"
	"net"
	"runtime"
	"strings"
	"testing"
	"time"

	"nmb/internal/speed/iperf3/fakeserver"
	"nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/tier"
)

func TestMain(m *testing.M) { host.Main(m) }

func random(p []byte) error {
	r := rand.NewChaCha8([32]byte{9})
	_, _ = r.Read(p)
	return nil
}

// routerConfig is the router's per-stream memory (RouterLimits of the engine: 32 KiB buffers).
func routerConfig(addr string, reverse bool, streams int) Config {
	return Config{Address: addr, Reverse: reverse, Streams: streams, Duration: time.Second, BlockSize: 32 << 10,
		RecvBuffer: 32 << 10, MaxResults: 64 << 10, ClientVersion: "NetworkMeasureBox/0.0.0-test"}
}

// heapDuringRun runs one test and, while its streams run, returns the bytes in use that the
// client package allocated (heap profile at rate 1, after two collections) and the whole heap.
func heapDuringRun(t *testing.T, srv *fakeserver.Server, cfg Config) (own, whole uint64) {
	t.Helper()
	clk := clock.New(time.Date(2026, time.November, 23, 8, 0, 0, 0, time.UTC), nil)
	deadline := tier.RealDeadline(t, 60*time.Second)
	done := make(chan error, 1)
	go func() {
		_, err := Run(deadline, cfg, Deps{Dial: (&net.Dialer{}).DialContext, Clock: clk, Random: random})
		done <- err
	}()
	if err := clk.BlockUntilWaiters(1, 10*time.Second); err != nil {
		t.Fatalf("the run never reached its window: %v", err)
	}
	own, whole = inUse()
	clk.Advance(cfg.Duration)
	if err := <-done; err != nil {
		t.Fatalf("run: %v", err)
	}
	return own, whole
}

// inUse sums the in-use bytes of the heap profile whose stacks pass through this package.
func inUse() (own, whole uint64) {
	runtime.GC()
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	recs := make([]runtime.MemProfileRecord, 4096)
	n, ok := runtime.MemProfile(recs, true)
	if !ok {
		return 0, ms.HeapAlloc
	}
	for _, r := range recs[:n] {
		if fromClient(r.Stack()) {
			own += uint64(r.InUseBytes()) // #nosec G115 -- in-use bytes are never negative
		}
	}
	return own, ms.HeapAlloc
}

func fromClient(stack []uintptr) bool {
	frames := runtime.CallersFrames(stack)
	for {
		f, more := frames.Next()
		if strings.HasPrefix(f.Function, "nmb/internal/speed/iperf3/client.") && !strings.Contains(f.Function, "_test") &&
			!strings.HasPrefix(f.Function, "nmb/internal/speed/iperf3/client.heap") && !strings.HasPrefix(f.Function, "nmb/internal/speed/iperf3/client.Test") {
			return true
		}
		if !more {
			return false
		}
	}
}

// perStreamBound is the most heap one stream may hold on the router: its one 32 KiB buffer and
// at most 12 KiB of bookkeeping (the connection, its poll descriptor, the dial's context and
// timers, the counters; measured 1.5-12 KiB). Goroutine stacks are not heap and not counted.
const perStreamBound = 44 << 10

// Router addendum (RT-1043b6 method): the client's heap grows by one buffer per stream and is
// otherwise flat, in both directions, so that 4 streams fit the router's 5 MiB budget.
func TestHeapPerStream(t *testing.T) {
	old := runtime.MemProfileRate
	runtime.MemProfileRate = 1
	defer func() { runtime.MemProfileRate = old }()
	for _, reverse := range []bool{false, true} {
		srv, err := fakeserver.Start()
		if err != nil {
			t.Fatal(err)
		}
		var first uint64
		for _, n := range []int{1, 2, 4} {
			srv.Push(fakeserver.Script{DownBytes: 64 << 10})
			own, whole := heapDuringRun(t, srv, routerConfig(srv.Addr(), reverse, n))
			t.Logf("reverse=%v streams=%d client_heap=%d B process_heap=%d B", reverse, n, own, whole)
			if n == 1 {
				first = own
				continue
			}
			further := uint64(n - 1) // #nosec G115 -- n is 2 or 4 here
			if per := (own - first) / further; own < first || per > perStreamBound {
				t.Errorf("reverse=%v: %d B per further stream (bound %d)", reverse, per, perStreamBound)
			}
		}
		srv.Close()
	}
}
