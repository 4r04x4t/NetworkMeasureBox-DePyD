package runner

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
	"nmb/internal/speedstore"
)

// Adopted from the independent check (round 2): wall-clock steps (back 3 h, forward 5 h) do not move the fixed-interval schedule.
func TestVerifyScheduleAfterClockStep(t *testing.T) {
	f := newFixture(t)
	f.r.Start()
	f.clk.StepWall(-3 * time.Hour)
	f.clk.StepWall(5 * time.Hour)
	f.advance(59 * time.Second)
	if len(f.rows()) != 0 {
		t.Fatal("a cycle before its time after the step")
	}
	f.advance(time.Second)
	eventually(t, "the first cycle", func() bool { return len(f.rows()) == 1 })
	f.clk.StepWall(-2 * time.Hour)
	f.advance(59 * time.Minute)
	if len(f.rows()) != 1 {
		t.Fatalf("%d rows before the interval after a step back", len(f.rows()))
	}
	f.advance(time.Minute)
	eventually(t, "the second cycle", func() bool { return len(f.rows()) == 2 })
}

// Adopted from the independent check (round 2): FirstDelay 0 is 2 min.
func TestVerifyDefaultFirstDelay(t *testing.T) {
	f := newFixture(t)
	r, err := New(Options{Clock: f.clk, Engine: f.eng, Store: f.store, Settings: f.settings, Links: f.links,
		Dial: func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("x") }})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	r.Start()
	if st := r.Status(); st.NextRunTS != testStart().Add(2*time.Minute).UnixMilli() {
		t.Errorf("next %d want %d", st.NextRunTS, testStart().Add(2*time.Minute).UnixMilli())
	}
}

// Adopted from the independent check (round 2): Stop(0) cancels the running job and every waiting one; each waiter has one cancelled row.
func TestVerifyStopCancelsWaiters(t *testing.T) {
	f := newFixture(t)
	started, release := block(f)
	defer close(release)
	first, _, _ := f.r.Submit()
	<-started
	w1, q1, _ := f.r.Submit()
	w2, q2, _ := f.r.Submit()
	if !q1 || !q2 {
		t.Fatal("not queued")
	}
	got := f.r.Stop(0)
	if len(got) != 3 {
		t.Fatalf("stopped %v", got)
	}
	for _, id := range []int64{first, w1, w2} {
		v := f.waitJob(id)
		if len(v.Rows) != 1 || v.Rows[0].ReasonCode != "cancelled" || v.Rows[0].Status != statusSkipped || !v.Rows[0].Stored {
			t.Errorf("job %d: %+v", id, v)
		}
	}
	if len(f.eng.calls()) != 1 {
		t.Errorf("engine runs %d", len(f.eng.calls()))
	}
}

// Round 2 B1 (adopted from the independent check): a daemon restart (a new memory store) forgets
// the period's usage; a scheduled run on a capped link is then data_count_failed, not run.
func TestVerifyCapAfterRestart(t *testing.T) {
	f := newFixture(t)
	f.edit(capConf(100))
	_ = f.store.Store.AddUsage("wan0", 150_000_000)
	if u, tr := f.store.UsageView(); !tr.PeriodKnown || u.PeriodBytes != 150_000_000 {
		t.Fatalf("view %+v %+v", u, tr)
	}
	st2, err := speedstore.Open(speedstore.Options{Clock: f.clk}) // the store after nmbd restarts
	if err != nil {
		t.Fatal(err)
	}
	f.store.Store = st2
	f.store.real = true
	s := f.runOne(false)
	if s.ReasonCode != "data_count_failed" || s.Status != statusSkipped {
		t.Errorf("after the restart: %+v", s)
	}
	t.Logf("scheduled run after the restart: %+v, engine runs %d, budget %+v", s, len(f.eng.calls()), func() any {
		if c := f.eng.calls(); len(c) > 0 {
			return c[0].Budget
		}
		return nil
	}())
	if len(f.eng.calls()) != 0 {
		t.Errorf("FAIL-OPEN: the engine ran over a cap reached before the restart (%s)", s.Status)
	}
}

// Adopted from the independent check (round 2): a scheduled cycle that finds a person's job waiting (lock free a moment) is busy, not run twice.
func TestVerifyEngineSeesNoTwoAtOnce(t *testing.T) {
	f := newFixture(t)
	var running, peak int
	ch := make(chan struct{}, 64)
	f.eng.set(func(ctx context.Context, _ speed.Request) speed.Result {
		ch <- struct{}{}
		running++
		if running > peak {
			peak = running
		}
		running--
		return okResult()
	})
	for range 5 {
		if _, _, err := f.r.Submit(); err != nil {
			t.Fatal(err)
		}
	}
	for range 5 {
		<-ch
	}
	if peak > 1 {
		t.Errorf("peak %d", peak)
	}
}

// Adopted from the independent check (round 2): a row whose engine never ran (dns_failed) or panicked: are bytes_down/up invented as 0?
func TestVerifyBytesOfRowsWithoutEngine(t *testing.T) {
	f := newFixture(t)
	f.edit(func(c *speedconf.Settings) { c.Iperf.TargetHost = "iperf.example" })
	f.person()
	r := f.rows()[0]
	t.Logf("dns_failed row: bytes_down %v bytes_up %v", r.BytesDown, r.BytesUp)
	if r.BytesDown != nil || r.BytesUp != nil {
		t.Errorf("dns_failed row carries bytes %d/%d though no engine ran", *r.BytesDown, *r.BytesUp)
	}
	g := newFixture(t)
	g.links.step = 5_000_000
	g.eng.panics = true
	g.person()
	r = g.rows()[0]
	if r.BytesDown != nil && *r.BytesDown == 0 {
		t.Errorf("panicked run: bytes_down 0 stored while the counter moved %d (counted %s)", 5_000_000, str(r.RawJSON))
	}
}

// Adopted from the independent check (round 2): a person's metered_undecided row is not held by
// the schedule's hourly note of the same link and reason (minor 3).
func TestVerifyPersonMeteredAfterScheduled(t *testing.T) {
	f := newFixture(t)
	f.links.class = "usb"
	s := f.runOne(false)
	v := f.person()
	t.Logf("scheduled %+v; person %+v; rows %d", s, v.Rows, len(f.rows()))
	if len(v.Rows) != 1 || !v.Rows[0].Stored {
		t.Errorf("the person's metered_undecided row was not stored: %+v", v.Rows)
	}
}
