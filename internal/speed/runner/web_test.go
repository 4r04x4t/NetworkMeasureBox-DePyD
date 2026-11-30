package runner

import (
	"errors"
	"testing"

	"nmb/internal/speed"
	"nmb/internal/speed/budget"
)

// Package RT-WEB-2: a run started from the web page (brief D5).

// RTWEB2-R16, R1: a web run is one row with trigger web; the engine is told a person started it,
// and the job is a person's for speed.job.
func TestWebRunRowTrigger(t *testing.T) {
	f := newFixture(t)
	id, queued, err := f.r.SubmitFrom(budget.OriginWeb)
	if err != nil || queued {
		t.Fatalf("SubmitFrom: %v %v", queued, err)
	}
	v := f.waitJob(id)
	if got, ok := f.r.Job(id); !ok || got.State != jobDone || got.Class != "person" {
		t.Errorf("Job: %+v %v", got, ok)
	}
	rows := f.rows()
	if v.Outcome != outcomeOK || len(rows) != 1 || rows[0].Trigger != "web" || rows[0].Status != "ok" {
		t.Fatalf("job %+v rows %+v", v, rows)
	}
	if req := f.eng.calls()[0]; req.Trigger != speed.TriggerPerson {
		t.Errorf("engine trigger %v", req.Trigger)
	}
	if _, ok := f.r.Job(id + 100); ok {
		t.Error("a job that never was is known")
	}
}

// RTWEB2 Q3: a web run is held to the data caps like a scheduled one (a person's over ssh is
// not): a reached cap is a skipped row and the engine never runs.
func TestWebRunIsHeldToTheCaps(t *testing.T) {
	f := newFixture(t)
	f.edit(capConf(1))
	_ = f.store.Store.AddUsage("wan0", 2_000_000)
	id, _, err := f.r.SubmitFrom(budget.OriginWeb)
	if err != nil {
		t.Fatal(err)
	}
	v := f.waitJob(id)
	rows := f.rows()
	if len(f.eng.calls()) != 0 || len(rows) != 1 || rows[0].Trigger != "web" || str(rows[0].ReasonCode) != string(budget.ReasonCapReached) {
		t.Fatalf("job %+v rows %+v engine runs %d", v, rows, len(f.eng.calls()))
	}
	if p := f.person(); p.Outcome != outcomeOK {
		t.Errorf("a person's run under the same cap: %+v", p)
	}
}

// RTWEB2-D5: a web run is not held by the line state (the schedule's rule), and a scheduled
// origin cannot be submitted.
func TestWebRunIsNotHeldByTheLine(t *testing.T) {
	f := newFixture(t)
	f.setLine("down")
	id, _, err := f.r.SubmitFrom(budget.OriginWeb)
	if err != nil {
		t.Fatal(err)
	}
	if v := f.waitJob(id); v.Outcome != outcomeOK || len(f.eng.calls()) != 1 {
		t.Errorf("job %+v", v)
	}
	if _, _, err := f.r.SubmitFrom(budget.OriginScheduled); !errors.Is(err, ErrClosed) {
		t.Errorf("a scheduled origin: %v", err)
	}
}

// RTWEB2-D5: Stop with a web job's id cancels that job and no other (the page never passes 0).
func TestStopOfAWebJobLeavesTheOthers(t *testing.T) {
	f := newFixture(t)
	started, release := block(f)
	first, _, _ := f.r.Submit() // a person's run over ssh holds the lock
	<-started
	web, queued, err := f.r.SubmitFrom(budget.OriginWeb)
	if err != nil || !queued {
		t.Fatalf("web run: %v %v", queued, err)
	}
	if ids := f.r.Stop(web); len(ids) != 1 || ids[0] != web {
		t.Fatalf("stopped %v", ids)
	}
	if v := f.waitJob(web); v.Reason != string(reasonCancelled) {
		t.Errorf("web job %+v", v)
	}
	if v, _ := f.r.Job(first); v.State != jobRunning {
		t.Errorf("the other job: %+v", v)
	}
	close(release)
	if v := f.waitJob(first); v.Outcome != outcomeOK {
		t.Errorf("the other job ended %+v", v)
	}
}
