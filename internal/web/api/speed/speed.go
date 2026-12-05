//go:build !router

// Package speed is the speed area of the general build's web API (brief S-02, part S-02b):
// speed.run, speed.stop, speed.results, the stream topic speed {job, latest} and the jobs of
// kind speed for GET /api/jobs/{id}. Handlers only parse and format; the measuring is the
// runner's (M-04), the rows are the speed store's (SPD-1), the server is S-01g's.
//
// Wiring (S-02w, the integrator's): fulld makes the area with New, passes it as the server's
// Config.Jobs (or one kind of a composite Jobs), then calls Register(srv) before Serve.
package speed

import (
	"errors"
	"sync"

	"nmb/internal/clock"
	"nmb/internal/speed/budget"
	"nmb/internal/speed/runner"
	"nmb/internal/speedstore"
	"nmb/internal/web/server"
)

// Runner is the part of M-04's runner the area uses (*runner.Runner).
type Runner interface {
	SubmitFrom(budget.Origin) (int64, bool, error)
	// SubmitEngine starts a run of one engine of the set, or "all" (package M-04c R6).
	SubmitEngine(o budget.Origin, engine string) (int64, bool, error)
	// Engines is the build's engine set in run order.
	Engines() []string
	Stop(id int64) []int64
	Job(id int64) (runner.JobView, bool)
	Status() runner.Status
	// Paused is the engines in a refusal pause and when each ends (package M-06 follow-up).
	Paused() []runner.EnginePause
	// ClearPause ends the refusal pause of one engine of the set or of all (package HEAL).
	ClearPause(engine string) ([]string, error)
}

// Rows is the speed store's reading side (*speedstore.Store): rows after an id, oldest first,
// and the newest id given out. Ids grow by one per row.
type Rows interface {
	LastID() int64
	Rows(afterID int64, limit int) (speedstore.Page, error)
}

// Registrar is where the area puts its routes and topic (*server.Server).
type Registrar interface {
	Register(server.Route) error
	RegisterTopic(server.Topic) error
}

// Deps are everything the area uses, all passed in.
type Deps struct {
	Clock  clock.Clock
	Runner Runner
	Rows   Rows
	// HistoryRows: Rows reads the history database (package S-02x); the cursor is v2.
	HistoryRows bool
	// Engine is [speedtest] automated_engine, read fresh on every start without an engine.
	Engine func() string
	// Audit records a clear of a refusal pause (event, the engines cleared); nil: not recorded.
	Audit func(event string, names []string)
}

// Area is the speed area: its limits, the page's own jobs and the jobs seam.
type Area struct {
	d    Deps
	base clock.Mono

	mu        sync.Mutex
	tests     window // starts, global for the box (RT-WEB-2 D8; orchestrator 2026-12-03)
	stops     window
	own       [ownKept]int64 // the jobs the page started, newest first; 0: none
	ownAt     clock.Mono     // when the page's newest job was started (monotonic)
	stopAsked stopSet
}

// New checks the dependencies and makes the area.
func New(d Deps) (*Area, error) {
	if d.Clock == nil || d.Runner == nil || d.Rows == nil || d.Engine == nil {
		return nil, errors.New("web/api/speed: missing dependency")
	}
	return &Area{d: d, base: d.Clock.Mono(), tests: newWindow(testGap, actionWindow, testsPerHour),
		stops: newWindow(stopGap, stopGap, 1), stopAsked: newStopSet()}, nil
}

// Register adds the routes and the topic of the area.
func (a *Area) Register(r Registrar) error {
	for _, rt := range a.routes() {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return r.RegisterTopic(a.topic())
}
