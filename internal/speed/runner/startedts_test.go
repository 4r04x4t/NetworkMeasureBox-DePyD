package runner

import (
	"testing"
	"time"
)

// S-02b fix B1: a job's start time is the runner's own (the wall time it took the lock), absent
// while it waits and absent when the clock was not synced (never a made-up time).
func TestJobViewStartedTS(t *testing.T) {
	f := newFixture(t)
	f.r.Start()
	f.clk.Advance(time.Second)
	started, release := block(f)
	first, _, _ := f.r.Submit()
	<-started
	at := f.clk.Wall().UnixMilli()
	second, queued, err := f.r.Submit()
	if err != nil || !queued {
		t.Fatalf("second: %v %v", queued, err)
	}
	if v, _ := f.r.Job(first); v.StartedTS == 0 || v.StartedTS > at {
		t.Fatalf("running job started_ts %d (now %d)", v.StartedTS, at)
	}
	if v, _ := f.r.Job(second); v.StartedTS != 0 {
		t.Fatalf("waiting job has started_ts %d", v.StartedTS)
	}
	close(release)
	f.waitJob(second)

	g := newFixture(t)
	g.setSync(false)
	g.r.Start()
	id, _, _ := g.r.Submit()
	if v := g.waitJob(id); v.StartedTS != 0 {
		t.Fatalf("unsynced clock gave started_ts %d", v.StartedTS)
	}
}
