package config

import (
	"context"
	"strconv"
	"sync/atomic"
	"testing"

	nmbclock "nmb/internal/clock"
	"nmb/internal/config/schema"
	"nmb/internal/statefile"
)

// TestLockFairAgainstBusyWriter: one store saves in a tight loop (it releases the lock and takes
// it again at once); a second store on the same folder must still get its saves in within the
// lock wait, every time (quality review: a polling waiter was starved). Both stores use the real
// clock: the wait is between two real lock holders.
func TestLockFairAgainstBusyWriter(t *testing.T) {
	b := newBed(t)
	b.write("[web]\nport = 8080\n[iperf]\nduration = 17\n")
	open := func() *Store {
		rule := statefile.DirRule{UID: me(), GID: statefile.AnyGroup}
		s, err := Open(Options{ConfigDir: b.confDir, ConfigRule: rule, VersionsDir: b.verDir, VersionsRule: rule, UID: me(),
			GID: statefile.AnyGroup, Clock: nmbclock.New(nil, nil), Table: schema.Load(), Origin: OriginNative, MaxVersions: 2})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	busy, waiter := open(), open()
	var stop atomic.Bool
	done := make(chan int)
	go func() {
		n := 0
		for !stop.Load() {
			if _, err := busy.Writer("api").Update(context.Background(), []Change{set("iperf.duration", strconv.Itoa(10+n%20))}); err == nil {
				n++
			}
		}
		done <- n
	}()
	for i := range 10 {
		if _, err := waiter.Writer("api").Update(context.Background(), []Change{set("web.port", strconv.Itoa(8081+i))}); err != nil {
			stop.Store(true)
			<-done
			t.Fatalf("save %d starved by a busy writer: %v", i, err)
		}
	}
	stop.Store(true)
	if n := <-done; n == 0 {
		t.Fatal("the busy writer never saved: the test proves nothing")
	}
	if v, _ := waiter.Snapshot().Get("web.port"); v != "8090" {
		t.Fatal("the waiter's last save is not in the file")
	}
}
