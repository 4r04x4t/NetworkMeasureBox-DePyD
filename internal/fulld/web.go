//go:build !router

package fulld

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"nmb/internal/config/schema"
	"runtime/debug"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/portcheck"
	"nmb/internal/routerd"
	"nmb/internal/trace"
	"nmb/internal/web/api/events"
	"nmb/internal/web/api/speed"
	"nmb/internal/web/api/status"
	"nmb/internal/web/login"
	"nmb/internal/web/server"
)

// The general web server of the full profile (package S-02w): internal/web/server with the
// general login (S-01h), the trust of [web] trusted_interfaces over the kernel's address table,
// and the API areas status (S-02a), speed (S-02b) and events (S-02c), serving the general Web UI
// (U-01). The router's lite page and its routes (/api/settings, the page's actions) are not
// served by the full build. The routerd body decides whether the port opens (owner decision A)
// and calls build once its status, probe and speed foundation started.

// generalWeb is what the builder keeps: the parts handed over before the server exists (the
// status feed and the outage reader come when the probe starts) and the made view.
type generalWeb struct {
	login   *login.General
	trusted []string
	addrs   func() (map[netip.Addr][]string, error)
	// trustCode is why [web] trusted_interfaces gave no list ("": none)
	trustCode string
	areas     []area
	events    *events.FileSource
	version   string
	box       boxConf // the owner's default page language (SETWEB)

	mu      sync.Mutex
	feed    *routerd.StatusFeed
	outages routerd.OutageReader
	view    *status.View
}

// area registers one later area's routes on the server, with the daemon's parts.
type area func(*server.Server, routerd.GeneralParts) error

// laterAreas are the areas registered after events: the settings area (S-02d, config.get and
// config.set and the boot settings' import; config.go, bootimport.go) and the Tailscale area (N-15g, ts.*; tailscale.go). The lite page's
// /api/settings routes are never served here.
func (p Places) laterAreas() []area {
	out := []area{configArea(p.webSettings(), p.stateFolder()), p.reportArea(), p.mailArea(), p.autoArea()}
	if p.TailscaleSocket != "" {
		out = append(out, tailscaleArea(p.TailscaleSocket))
	}
	return out
}

// setFeed takes the status feed (routerd.WebDeps.Status) and gives it to the view once made.
func (g *generalWeb) setFeed(f routerd.StatusFeed) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.feed = &f
	if g.view != nil {
		g.view.Attach(statusFeed(f))
	}
}

// setOutages takes the outage list's reader (routerd.WebDeps.Outages): the events area's source
// at once, and the view once made.
func (g *generalWeb) setOutages(r routerd.OutageReader) {
	g.events.Attach(eventsReader(r))
	g.mu.Lock()
	defer g.mu.Unlock()
	g.outages = r
	if g.view != nil {
		g.view.AttachOutages(statusReader(r))
	}
}

// running is the server with the view's loop: Close ends both and waits for the loop's end
// (viewStopWait at most).
type running struct {
	*server.Server
	stop   context.CancelFunc
	done   chan struct{} // closed when the view's Run returned
	traces *trace.Service
	ports  *portcheck.Service
	clk    clock.Clock // bounds Close's wait
}

// viewStopWait bounds Close's wait for the view's loop.
const viewStopWait = time.Second

func (r running) Close() {
	r.stop()
	r.Server.Close()
	r.traces.Close()
	r.ports.Close()
	t := r.clk.NewTimer(viewStopWait)
	defer t.Stop()
	select {
	case <-r.done:
	case <-t.C():
	}
}

// build makes the server and registers every area (routerd.WebDeps.General).
func (g *generalWeb) build(p routerd.GeneralParts) (routerd.GeneralServer, error) {
	if p.UI == nil || p.Record == nil {
		return nil, errors.New("fulld: the web server needs the UI and the status record")
	}
	trust := g.trust(p.Clock, p.Warn)
	area, err := speedArea(p)
	if err != nil {
		return nil, err
	}
	traces, traceArea, err := newTrace(p.Clock)
	if err != nil {
		return nil, err
	}
	g.box.p.llm.setTrace(traces) // the AI summary's latest traceroute (LLMB)
	ports, portArea, err := newPortCheck(p.Clock)
	if err != nil {
		return nil, err
	}
	jobs := jobKinds{"trace": traceArea, "portcheck": portArea}
	if area != nil {
		jobs["speed"] = area
	}
	cfg := server.Config{Clock: p.Clock, UI: p.UI, Auth: g.login, Health: health(p.Record),
		Trust: trust.Trust, Interface: trust.Interface, Notice: p.Notice, Audit: p.Audit,
		Language:      func() string { return g.box.stored()["web.language"] },
		PublicResults: g.box.p.publicResults(schema.Load()), PublicPeer: lanPeer(trust.Interface, kernelPrefixes), Jobs: jobs}
	srv, err := server.New(cfg)
	if err != nil {
		return nil, err
	}
	view, err := g.newView(p, cfg.Health)
	if err == nil {
		err = g.register(srv, view, area, p)
	}
	if err == nil {
		err = traceArea.Register(srv)
	}
	if err == nil {
		err = portArea.Register(srv)
	}
	if err != nil {
		srv.Close() // made and never served; the view's loop is not started yet
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := running{Server: srv, stop: cancel, done: make(chan struct{}), traces: traces, ports: ports, clk: p.Clock}
	go runAutoRebootLoop(ctx, p.Clock, g.box.p.newAutoRebootDeps(p.Clock, p))
	go func() { defer close(r.done); view.Run(ctx) }()
	return r, nil
}

// trust is the server's one InterfaceTrust: the kernel's address table and the listed names.
// A read of the address table that fails is one warning line (warn; nil: not said).
func (g *generalWeb) trust(clk clock.Clock, warn func(event, msg, reason string)) server.InterfaceTrust {
	failed := func(reason string) {
		if warn != nil {
			warn(EventIfaceReadFailed, msgIfaceReadFailed, reason)
		}
	}
	return server.InterfaceTrust{Lookup: newIfaceTable(clk, g.addrs, failed).Lookup, Listed: g.trusted}
}

// register adds the areas' routes and topics: status, speed (when the daemon has a runner and
// a store), events, then the later areas. server.StatusTopic (the component record) is not
// registered under "status": the status area's topic has that name (brief S-02a).
func (g *generalWeb) register(srv *server.Server, view *status.View, area *speed.Area, p routerd.GeneralParts) error {
	if err := view.Register(srv); err != nil {
		return err
	}
	if area != nil {
		if err := area.Register(srv); err != nil {
			return err
		}
	}
	var src events.Source = g.events
	if st := historyOf(p); st != nil { // the history database (S-02x): cursor v2
		if s, err := events.NewStoreSource(outageRowsOf(st)); err == nil {
			src = s.WithEvents(ooniEventsOf(st, p.Clock))
		}
	}
	if err := events.Register(srv, events.Deps{Source: src}); err != nil {
		return err
	}
	for _, reg := range g.areas {
		if err := reg(srv, p); err != nil {
			return err
		}
	}
	return nil
}

// newView makes the status view and gives it what was handed over before.
func (g *generalWeb) newView(p routerd.GeneralParts, health func() string) (*status.View, error) {
	d := status.Deps{Clock: p.Clock, Health: health, Version: g.version}
	if r := p.Runner; r != nil {
		d.Runner = r.Status
	}
	if p.Store != nil {
		d.Rows = p.Store
	}
	if h, ok := p.History.(*History); ok && h != nil && h.db != nil { // the history database (S-02y)
		d.Rows, d.Window, d.InitialLine = historyRows{st: h.db, clk: h.clk}, statusWindow(h), statusLineSince(h)
	}
	v, err := status.New(d)
	if err != nil {
		return nil, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.view = v
	if g.feed != nil {
		v.Attach(statusFeed(*g.feed))
	}
	if g.outages != nil {
		v.AttachOutages(statusReader(g.outages))
	}
	return v, nil
}

// speedArea is the speed area over the daemon's runner and store; nil without either.
func speedArea(p routerd.GeneralParts) (*speed.Area, error) {
	if p.Runner == nil || p.Store == nil {
		return nil, nil
	}
	read := p.Settings
	engine := func() string {
		if read == nil {
			return ""
		}
		return string(read().Speedtest.AutomatedEngine)
	}
	d := speed.Deps{Clock: p.Clock, Runner: p.Runner, Rows: p.Store, Engine: engine, Audit: p.Audit}
	if st := historyOf(p); st != nil { // the history database (S-02x): cursor v2
		d.Rows, d.HistoryRows = historyRows{st: st, clk: p.Clock}, true
	}
	return speed.New(d)
}

// health maps the published record's state to /api/health's: ok, degraded and starting as they
// are, stopping as degraded, anything else (failed, unreadable) failed.
func health(record func() ([]byte, error)) func() string {
	return func() string {
		b, err := record()
		if err != nil {
			return server.HealthFailed
		}
		var r struct {
			State string `json:"state"`
		}
		if json.Unmarshal(b, &r) != nil {
			return server.HealthFailed
		}
		switch r.State {
		case server.HealthOK, server.HealthDegraded, server.HealthStarting:
			return r.State
		case "stopping":
			return server.HealthDegraded
		}
		return server.HealthFailed
	}
}

// statusFeed is routerd's feed in the view's form.
func statusFeed(f routerd.StatusFeed) status.Feed { return status.Feed{Line: f.Line, Probe: f.Probe} }

// statusReader is routerd's outage reader in the view's form (without the store code).
func statusReader(r routerd.OutageReader) status.OutageReader {
	return func(after int64, limit int) status.OutagePage {
		p := r(after, limit)
		return status.OutagePage{Rows: p.Rows, More: p.More, Open: p.Open}
	}
}

// eventsReader is routerd's outage reader in the events area's form.
func eventsReader(r routerd.OutageReader) events.OutageReader {
	return func(after int64, limit int) events.OutagePage {
		p := r(after, limit)
		return events.OutagePage{Rows: p.Rows, More: p.More, Open: p.Open}
	}
}

// revision is the build's revision (12 hex characters) for status.get's version; "" when the
// build recorded none (null on the page: never an invented version).
func revision(read func() (*debug.BuildInfo, bool)) string {
	const revLen = 12
	info, ok := read()
	if !ok || info == nil {
		return ""
	}
	for _, s := range info.Settings {
		if s.Key == "vcs.revision" && len(s.Value) >= revLen && validRevision(s.Value[:revLen]) {
			return s.Value[:revLen]
		}
	}
	return ""
}

// loginWatch reads web_login at most every loginRead and decides the hourly notice.
type loginWatch struct {
	state func() string
	clk   clock.Clock

	mu     sync.Mutex
	at     clock.Mono
	set    bool
	last   string
	notice LoginNotice
}

// loginRead is how long one reading of the two login files is used.
const loginRead = 10 * time.Second

// State is the record member web_login (routerd.WebDeps.LoginState).
func (w *loginWatch) State() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.read()
}

func (w *loginWatch) read() string {
	now := w.clk.Mono()
	if !w.set || now.Sub(w.at) >= loginRead {
		w.last, w.at, w.set = w.state(), now, true
	}
	return w.last
}

// Notice is routerd.WebDeps.LoginNotice: web_default_login when LoginNotice says it is due.
func (w *loginWatch) Notice(since time.Duration) (string, string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.notice.Due(since, w.read()) {
		return NoticeDefaultLogin, NoticeDefaultMsg
	}
	return "", ""
}

// newGeneralWeb makes the builder over p's login files, settings and the kernel's addresses.
func (p Places) newGeneralWeb(gl *login.General) *generalWeb {
	trusted, code := speedconf.TrustedInterfaces(p.speedconfSource())
	return &generalWeb{login: gl, trusted: trusted, trustCode: code, addrs: kernelAddrs,
		events: events.NewFileSource(), areas: p.laterAreas(), version: revision(debug.ReadBuildInfo), box: boxConf{p}}
}

// speedconfSource is the settings file's place.
func (p Places) speedconfSource() speedconf.Source {
	return speedconf.Source{Folder: p.ConfFolder, Owner: p.RootUID}
}
