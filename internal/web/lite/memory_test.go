package lite

import (
	"bufio"
	"io"
	"runtime"
	"testing"
)

// memoryBound is what every allowed connection together may hold on the heap and in goroutine
// stacks while open: four live streams and four idle keep-alive connections. Measured (go1.27.4,
// docs/briefs/RT-WEB-1.md section 5): 157 kB on linux/mips under QEMU user mode, 140 kB on amd64,
// the test's own client side included; the bound leaves room for the runtime's size classes, not
// for a second buffer per connection.
const memoryBound = 256 << 10

func heapAndStacks() uint64 {
	runtime.GC()
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc + m.StackInuse
}

// RTWEB-R11: the server's memory with every connection slot in use is bounded and small against
// the daemon's own 2.2 MB.
func TestMemoryOfOpenConnections(t *testing.T) {
	b := newBed(t, nil)
	b.get("/api/status") // the first request's one-time allocations are not a connection's cost
	before := heapAndStacks()
	var closers []io.Closer
	for range DefaultMaxStreams {
		c, ev := b.openStream("line,targets,outage,speed,sys,mem")
		for range len(Topics()) {
			ev.next()
		}
		closers = append(closers, c)
	}
	for range DefaultMaxConns - DefaultMaxStreams {
		c := b.dial("127.0.0.1:40006")
		if r := send(t, c, bufio.NewReader(c), "GET /api/status HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n", false); r.status != 200 {
			t.Fatalf("keep-alive connection: %d", r.status)
		}
		closers = append(closers, c)
	}
	if n, s := b.srv.Conns(); n != DefaultMaxConns || s != DefaultMaxStreams {
		t.Fatalf("%d connections, %d streams", n, s)
	}
	open := heapAndStacks()
	for _, c := range closers {
		_ = c.Close()
	}
	waitFor(t, "every connection to end", func() bool { n, _ := b.srv.Conns(); return n == 0 })
	held := int64(open) - int64(before) // #nosec G115 -- heap sizes of a test process
	t.Logf("%s/%s: %d connections (%d streams) hold %d B of heap and stacks (the test's own client side included)",
		runtime.GOOS, runtime.GOARCH, DefaultMaxConns, DefaultMaxStreams, held)
	if held > memoryBound {
		t.Errorf("open connections hold %d B, bound %d", held, memoryBound)
	}
}
