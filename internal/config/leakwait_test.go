package config

import (
	"context"
	"runtime"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"nmb/internal/testbed/tier"
)

// openFDs counts this process's open descriptors below 4096 (fcntl F_GETFD on each).
func openFDs(t *testing.T) int {
	t.Helper()
	n := 0
	for fd := range 4096 {
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); err == nil {
			n++
		}
	}
	return n
}

// TestTimedOutSavesLeaveOneWaiter: against a lock a hung holder keeps, 20 saves that time out
// leave at most one waiter goroutine and one descriptor behind (later saves refuse busy at
// once); after the holder lets go the waiter ends and the next save works (verify finding).
func TestTimedOutSavesLeaveOneWaiter(t *testing.T) {
	b := newBed(t)
	b.write("[web]\nport = 8080\n")
	s := b.open()
	release := holdLock(t, b)
	goroutines, fds := runtime.NumGoroutine(), openFDs(t)
	for i := range 20 {
		done := make(chan error, 1)
		go func() {
			_, err := s.Writer("api").Update(context.Background(), []Change{set("web.port", "9000")})
			done <- err
		}()
		if i == 0 {
			if err := b.clock.BlockUntilPending(2, 0); err != nil {
				t.Fatal(err)
			}
			b.clock.Advance(LockWait)
		}
		if err := <-done; reasonOf(err) != "busy" {
			t.Fatalf("save %d: %v", i, err)
		}
	}
	// a save's goroutine ends just after its send on done: give the ended ones time to go (under
	// qemu-user that took longer than the count; router:test of RTFINAL)
	g := runtime.NumGoroutine() - goroutines
	for wait := 0; g > 1 && wait < 200; wait++ {
		time.Sleep(10 * time.Millisecond)
		g = runtime.NumGoroutine() - goroutines
	}
	if g > 1 {
		t.Fatalf("%d goroutines left behind", g)
	}
	if n := openFDs(t) - fds; n > 1 {
		t.Fatalf("%d descriptors left behind", n)
	}
	release()
	hung := tier.RealDeadline(t, waitLimit)
	for s.abandoned.Load() > 0 {
		select {
		case <-hung.Done():
			t.Fatal("the abandoned waiter did not end after the release")
		default:
			runtime.Gosched()
		}
	}
	if _, err := update(s, "api", set("web.port", "9001")); err != nil {
		t.Fatal(err)
	}
}
