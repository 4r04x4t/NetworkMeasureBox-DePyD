package main

import (
	"bytes"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeClock moves only when the code under test sleeps.
type fakeClock struct {
	mu    sync.Mutex
	now   time.Time
	slept time.Duration
}

func (f *fakeClock) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *fakeClock) Sleep(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
	f.slept += d
}

// DIAG-1: the cap holds: 64 KiB at 64 kbit/s (8 KiB/s) take about 8 s of the clock less the
// first chunk the bucket starts with, and every byte arrives in order.
func TestCappedCopyKeepsTheRate(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789abcdef"), 4096)
	c := &fakeClock{now: time.Unix(1795000000, 0)}
	var out bytes.Buffer
	if err := capped(&out, bytes.NewReader(data), newBucket(c, 64_000)); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), data) {
		t.Fatal("the copy is not the data")
	}
	want := time.Duration(float64(len(data)-chunk) / 8000 * float64(time.Second))
	if c.slept < want-time.Second || c.slept > want+time.Second {
		t.Fatalf("slept %v for %d bytes at 8000 B/s, want about %v", c.slept, len(data), want)
	}
}

// DIAG-1: without a cap a fast source would not wait at all; a cap far above the data's size
// waits for nothing either (the test above fails when wait does nothing).
func TestHighCapWaitsLittle(t *testing.T) {
	c := &fakeClock{now: time.Unix(1795000000, 0)}
	var out bytes.Buffer
	if err := capped(&out, strings.NewReader("short"), newBucket(c, 100_000_000)); err != nil || out.String() != "short" {
		t.Fatalf("copy %q, %v", out.String(), err)
	}
	if c.slept > time.Millisecond {
		t.Fatalf("slept %v", c.slept)
	}
}

// DIAG-1: the relay carries both directions and ends when the address's side closes.
func TestRelayBothWays(t *testing.T) {
	ours, theirs := net.Pipe()
	c := &fakeClock{now: time.Unix(1795000000, 0)}
	up := "from the guest"
	down := strings.Repeat("from the server ", 512)
	got := make(chan string, 1)
	go func() {
		buf := make([]byte, len(up))
		_, _ = io.ReadFull(theirs, buf)
		got <- string(buf)
		_, _ = theirs.Write([]byte(down))
		_ = theirs.Close()
	}()
	var out bytes.Buffer
	if err := relay(ours, strings.NewReader(up), &out, c, 64_000, 64_000); err != nil {
		t.Fatal(err)
	}
	if g := <-got; g != up {
		t.Fatalf("the address got %q", g)
	}
	if out.String() != down {
		t.Fatalf("the guest got %d bytes, want %d", out.Len(), len(down))
	}
}

func TestUsage(t *testing.T) {
	var e bytes.Buffer
	for _, a := range [][]string{nil, {"-connect", "127.0.0.1:1", "-down-bps", "10"}, {"-connect", "x", "extra"}} {
		if code := run(a, strings.NewReader(""), io.Discard, &e); code != exitUsage {
			t.Errorf("%v: exit %d", a, code)
		}
	}
}
