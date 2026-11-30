package log

import (
	"errors"
	"testing"
)

// T-C03-63 (REQ-RM-1430's cost per line): figures, not a pass/fail limit; the notes record them.

func benchCore(b *testing.B) *Logger {
	b.Helper()
	c, err := NewCore(Options{Clock: newBenchClock(), PID: 1, Scrubber: &fakeScrubber{needles: []string{"test-token-x"}},
		Synced: func() bool { return true }, Settings: DefaultSettings()})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(c.Close)
	l, err := c.Register(CompNetd(), ComponentOptions{})
	if err != nil {
		b.Fatal(err)
	}
	return l
}

// A debug line with the component at info: encoded and scrubbed for the ring.
func BenchmarkDebugLineAtInfo(b *testing.B) {
	l := benchCore(b)
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		l.Debug("dhcp_detail", "a debug detail", Iface("iface", "eth0"), Int("i", int64(i)), Str("state", "bound"))
	}
}

// A trace line while the component is not at trace: one atomic load.
func BenchmarkDisabledTrace(b *testing.B) {
	l := benchCore(b)
	b.ReportAllocs()
	for b.Loop() {
		l.Trace("packet", "a packet")
	}
}

// Ring append under 8 goroutines.
func BenchmarkRingParallel(b *testing.B) {
	l := benchCore(b)
	b.SetParallelism(8)
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			i++
			l.Info("tick", "a tick", Int("i", int64(i)))
		}
	})
}

// An error line with its call-site stack.
func BenchmarkErrorWithStack(b *testing.B) {
	l := benchCore(b)
	err := errors.New("a failure")
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		l.Error("failed", "it failed", err, Int("i", int64(i)))
	}
}

// A tail flush of 32 KiB to PERSIST.
func BenchmarkTailFlush(b *testing.B) {
	f := compFolders(b, "netd")
	clk := newBenchClock()
	c, err := NewCore(Options{Clock: clk, PID: 1, Scrubber: &fakeScrubber{}, Settings: DefaultSettings()})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(c.Close)
	l, err := c.Register(CompNetd(), f.options(1, ramFS(48<<20)))
	if err != nil {
		b.Fatal(err)
	}
	line := make([]byte, 255)
	for i := range line {
		line[i] = 'x'
	}
	line = append(line, '\n')
	b.ResetTimer()
	for b.Loop() {
		for range 128 {
			l.st.tail.add(line)
		}
		l.st.tail.ioMu.Lock()
		l.st.tail.flushLocked()
		l.st.tail.ioMu.Unlock()
	}
}
