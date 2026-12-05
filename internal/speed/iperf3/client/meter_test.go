package client

import (
	"sync"
	"testing"
	"time"

	"nmb/internal/speed"
	"nmb/internal/testbed/clock"
)

// Gate INT-2b: two streams that account at the same time must leave the Meter at the last total.
// A stale store of one stream after the newer store of the other left the live figure below
// what was read, so a runner waiting for the try's payload waited for ever.
func TestMeterEndsAtTheTotalWithConcurrentStreams(t *testing.T) {
	const streams, per = 4, 20000
	clk := clock.New(time.Date(2026, time.November, 23, 8, 0, 0, 0, time.UTC), nil)
	for round := range 20 {
		m := &speed.Meter{}
		s := newSession(Config{Streams: streams}, Deps{Clock: clk, Meter: m}, [37]byte{})
		accountAtOnce(s, streams, per)
		want := uint64(streams / 2 * per)
		if got := m.Load(); got.BytesDown != want || got.BytesUp != want {
			t.Fatalf("round %d: meter %+v, want %d each way", round, got, want)
		}
	}
}

// accountAtOnce: n streams, half senders, each accounting one byte per times at the same time.
func accountAtOnce(s *session, n, per int) {
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range per {
				s.account(1, i%2 == 0)
			}
		}()
	}
	wg.Wait()
}
