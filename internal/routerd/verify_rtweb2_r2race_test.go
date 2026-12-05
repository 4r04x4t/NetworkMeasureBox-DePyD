package routerd

import (
	"sync"
	"testing"
	"time"
)

// Verifier, fix round 2: enter (webactions.go) reads a.busy after it gave the lock back. Many
// goroutines enter and leave at once; run with -race.
func TestVerifyR2EnterAndLeaveAtOnce(t *testing.T) {
	b := newActBed(t, actRootConf)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 3000 {
				b.a.Settings()
			}
		}()
	}
	for range 200 {
		b.clk.Advance(askWindow + time.Second)
	}
	wg.Wait()
}
