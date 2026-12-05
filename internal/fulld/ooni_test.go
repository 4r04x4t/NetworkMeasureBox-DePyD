//go:build !router

package fulld

import (
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"nmb/internal/ooni"
	"nmb/internal/oonisvc"
	"nmb/internal/speed/cron"
	"nmb/internal/store"
	fake "nmb/internal/testbed/clock"
)

type ooniBed struct {
	mu      sync.Mutex
	runs    []oonisvc.Request
	running string
	events  []store.Event
	consent bool
	upload  bool
}

func newOONIRuns(t *testing.T, b *ooniBed, clk *fake.FakeClock, reports string) *ooniRuns {
	spec, err := cron.Parse("30 3 * * 0")
	if err != nil {
		t.Fatal(err)
	}
	return &ooniRuns{clk: clk, last: clk.Wall(), reports: ooni.Folder{Path: reports},
		spec:    func() (cron.Spec, bool) { return spec, true },
		consent: func() (ooni.Consent, bool) { return ooni.Consent{Upload: b.upload}, b.consent },
		ask: func(req oonisvc.Request) (oonisvc.Response, error) {
			b.mu.Lock()
			defer b.mu.Unlock()
			if req.Op == oonisvc.OpRun {
				b.runs = append(b.runs, req)
				b.running = "20261206T033000Z"
				return oonisvc.Response{RunID: b.running}, nil
			}
			return oonisvc.Response{Running: b.running}, nil
		},
		event: func(e store.Event) { b.mu.Lock(); b.events = append(b.events, e); b.mu.Unlock() }}
}

func (b *ooniBed) count() (int, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.runs), len(b.events)
}

// TestWeeklySchedule: Sunday 03:30 by default, once; nothing without the owner's consent
// (REQ-RE-0093, REQ-CL-0422: off by default); the run is followed and one event row written.
func TestWeeklySchedule(t *testing.T) {
	for _, c := range []struct {
		consent bool
		want    int
	}{{false, 0}, {true, 1}} {
		b := &ooniBed{consent: c.consent}
		clk := fake.New(time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC), nil) // a Saturday
		reports := t.TempDir()
		o := newOONIRuns(t, b, clk, reports)
		start := clk.Wall()
		for m := time.Minute; m <= 15*time.Hour+29*time.Minute; m += time.Minute { // to Sunday 03:29
			o.check(start.Add(m))
		}
		if n, _ := b.count(); n != 0 {
			t.Fatalf("ran before its time")
		}
		o.check(start.Add(15*time.Hour + 30*time.Minute))
		o.check(start.Add(15*time.Hour + 31*time.Minute))
		if n, _ := b.count(); n != c.want {
			t.Fatalf("%+v: %d runs", c, n)
		}
		if c.want == 0 {
			continue
		}
		if r := b.runs[0]; r.Upload || len(r.Groups) != 3 {
			t.Fatalf("%+v", r)
		}
		rec := `{"id":"20261206T033000Z","groups":["websites","im","middlebox"],"target":false,"upload":false,"outcome":"ok","started_utc":"2026-12-06T03:30:00Z","ended_utc":"2026-12-06T03:50:00Z","version":"v3.31.1"}`
		if err := os.WriteFile(filepath.Join(reports, ooni.RunName("20261206T033000Z")), []byte(rec), 0o600); err != nil {
			t.Fatal(err)
		}
		b.mu.Lock()
		b.running = ""
		b.mu.Unlock()
		clk.Advance(time.Hour)
		waitEvent(t, b)
		if n, ev := b.count(); n != 1 || ev != 1 || b.events[0].Kind != eventOONIRun || b.events[0].Severity != "info" {
			t.Fatalf("%d runs, events %+v", n, b.events)
		}
		for m := 16 * time.Hour; m < 7*24*time.Hour+15*time.Hour; m += time.Minute { // to the next Sunday 03:29
			o.check(start.Add(m))
		}
		if n, _ := b.count(); n != 1 {
			t.Fatal("ran twice in a week")
		}
	}
}

// waitEvent waits for the follow's callbacks (each AfterFunc runs on its own goroutine).
func waitEvent(t *testing.T, b *ooniBed) {
	t.Helper()
	ch := make(chan struct{})
	go func() {
		for {
			if _, ev := b.count(); ev > 0 {
				close(ch)
				return
			}
			runtime.Gosched()
		}
	}()
	select {
	case <-ch:
	case <-t.Context().Done():
	}
}

// OPENS-1 item 3: a due run waits while a speed test runs and starts once it ended (within
// ooniHoldMax); a run held longer is skipped with an ooni_run event, outcome skipped_busy. A
// followed run is the speed schedule's heavy job until its record is written.
func TestScheduleWaitsForSpeedTest(t *testing.T) {
	for _, c := range []struct {
		busyFor time.Duration
		runs    int
		skipped bool
	}{{10 * time.Minute, 1, false}, {ooniHoldMax + 2*time.Minute, 0, true}} {
		b := &ooniBed{consent: true}
		clk := fake.New(time.Date(2026, 12, 6, 3, 29, 0, 0, time.UTC), nil) // Sunday, the slot is 03:30
		o := newOONIRuns(t, b, clk, t.TempDir())
		busyUntil := clk.Wall().Add(time.Minute + c.busyFor)
		var now time.Time
		o.speedBusy = func() bool { return now.Before(busyUntil) }
		for m := time.Minute; m <= ooniHoldMax+5*time.Minute; m += time.Minute {
			now = clk.Wall().Add(m)
			o.check(now)
		}
		n, _ := b.count()
		if n != c.runs {
			t.Fatalf("%+v: %d runs", c, n)
		}
		b.mu.Lock()
		got := len(b.events) == 1 && b.events[0].Kind == eventOONIRun && string(b.events[0].Params) == `{"outcome":"skipped_busy"}`
		b.mu.Unlock()
		if got != c.skipped {
			t.Fatalf("%+v: skipped event %v", c, b.events)
		}
		if o.Running() != (c.runs == 1) {
			t.Fatalf("%+v: the started run is not the speed schedule's heavy job", c)
		}
	}
}
