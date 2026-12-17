//go:build !router

// Package status is the status area of the general build's web API (brief S-02, part S-02a):
// status.get, GET /api/status, and the stream topic status, both serving the same object
// (F-04e 4.12: the topic status is the status.get object; amendment A1 adds line).
//
// The object is built by a View, never by a request (KF-0243, S02-R01): Run polls cheap
// markers once a second (the line state, the runner's state, the speed store's newest id) and
// rebuilds only when one moved; the 24-h ping figures (R-01's figures.Compute over the minute
// rows it collected and the outage list) are computed once a minute. The route and the topic
// read the last built bytes.
//
// Unknown is null (S02-R02); a member the general build has no source for is absent (Wi-Fi,
// clients, live traffic, port checks, chart, ISP, public address, latest_script: no M-10);
// system_info.setup is absent until C-11. A store that cannot be read makes its members null,
// the answer stays 200 (S02-R03).
//
// Wiring (S-02w, the integrator's): fulld makes the view with New, sets
// routerd.WebDeps.Status to hand routerd's StatusFeed to View.Attach (Line, Probe) and
// routerd.WebDeps.Outages to View.AttachOutages (as events.FileSource), starts View.Run in a
// goroutine and calls Register(srv) before Serve. S-01g-3's server.StatusTopic (the component
// record) is not registered under the name status.
package status

import (
	"errors"
	"nmb/internal/report/figures"
	"sync"
	"sync/atomic"

	"nmb/internal/clock"
	"nmb/internal/probe/engine"
	"nmb/internal/probe/outage"
	"nmb/internal/speed/runner"
	"nmb/internal/speedstore"
	"nmb/internal/web/server"
)

// Rows is the speed store's reading side (*speedstore.Store): rows after an id, oldest first,
// and the newest id given out. Ids grow by one per row.
type Rows interface {
	LastID() int64
	Rows(afterID int64, limit int) (speedstore.Page, error)
}

// OutagePage is one page of routerd's outage list (routerd.OutagePage without its store code).
type OutagePage struct {
	Rows []outage.Row
	More bool
	Open *outage.Row
}

// OutageReader reads the closed rows with an id above after, limit at most, oldest first; the
// last page carries the open outage (routerd.OutageReader).
type OutageReader func(after int64, limit int) OutagePage

// Feed is what routerd hands over once its probe started (routerd.StatusFeed): the line state
// (outage.LineUp, …; nil: no outage engine) and the probe's targets with their latest finished
// minute (nil: no probe).
type Feed struct {
	Line  func() string
	Probe func() []engine.TargetReading
}

// Registrar is where the area puts its route and topic (*server.Server).
type Registrar interface {
	Register(server.Route) error
	RegisterTopic(server.Topic) error
}

// Deps are everything the view uses, all passed in. Version and Model are read once at the
// start ("" unknown: null). Runner nil: is_measuring null and no schedule. Rows nil: the speed
// members are null.
type Deps struct {
	Clock   clock.Clock
	Health  func() string
	Version string
	Model   string
	Runner  func() runner.Status
	Rows    Rows
	// Window reads the minutes and the outages of [start, end) (wall ms) from the history
	// database (package S-02y); target ids are the probe's index + 1. nil: the in-memory ring
	// and routerd's outage list. ok false: not read, the figures are not known this minute.
	Window func(start, end int64) (minutes []figures.Minute, outages []outage.Row, ok bool)
	// InitialLine, when set, supplies a persisted transition time (wall ms) for the first
	// known line state observed after startup so line.since_ts survives a daemon restart.
	InitialLine func(state string, wall int64) (sinceTS int64, ok bool)
}

// View builds the status.get object and keeps the last one.
type View struct {
	d       Deps
	feed    atomic.Pointer[Feed]
	outages atomic.Pointer[OutageReader]

	cur     atomic.Pointer[[]byte]
	sigMu   sync.Mutex
	changed chan struct{} // closed when cur changes, then replaced

	bmu sync.Mutex // the builder's state below
	b   builder
}

// New checks the dependencies and makes the view (nothing built yet).
func New(d Deps) (*View, error) {
	if d.Clock == nil || d.Health == nil {
		return nil, errors.New("web/api/status: missing dependency")
	}
	return &View{d: d, changed: make(chan struct{}), b: newBuilder()}, nil
}

// Attach gives the view routerd's feed (once the probe started; again replaces it).
func (v *View) Attach(f Feed) { v.feed.Store(&f) }

// AttachOutages gives the view routerd's outage list.
func (v *View) AttachOutages(r OutageReader) {
	if r != nil {
		v.outages.Store(&r)
	}
}

// Register adds the route and the topic of the area.
func (v *View) Register(r Registrar) error {
	if err := r.Register(v.route()); err != nil {
		return err
	}
	return r.RegisterTopic(v.topic())
}

// Bytes is the last built object (nil: none yet).
func (v *View) Bytes() []byte {
	if p := v.cur.Load(); p != nil {
		return *p
	}
	return nil
}

// store makes b the current object and wakes the topic's watchers when it differs.
func (v *View) store(b []byte) {
	if old := v.cur.Load(); old != nil && string(*old) == string(b) {
		return
	}
	v.cur.Store(&b)
	v.sigMu.Lock()
	close(v.changed)
	v.changed = make(chan struct{})
	v.sigMu.Unlock()
}

// signal is the channel closed at the next change.
func (v *View) signal() <-chan struct{} {
	v.sigMu.Lock()
	defer v.sigMu.Unlock()
	return v.changed
}
