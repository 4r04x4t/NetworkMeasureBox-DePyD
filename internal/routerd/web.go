package routerd

import (
	"slices"
	"sync/atomic"
	"time"

	"nmb/internal/clock"
	"nmb/internal/rcfgspool"
	"nmb/internal/speedstore"
	"nmb/internal/statefile"
	"nmb/internal/status"
	"nmb/internal/web/lite"
	"nmb/internal/web/ui"
)

// The read-only web server of the router build (package RT-WEB-1; docs/briefs/RT-WEB-1.md). It
// is wired here and lives in internal/web/lite: the daemon gives it its published status record,
// its outage list and its speed test rows, and nothing else. The loop never waits for it: the
// server runs on goroutines of its own, a failed listen is tried again at a later tick, and a
// panic in it is counted and never ends the daemon (measuring comes first).
//
// The status record gets: web (starting, listening, or the reason the port is not open),
// web_conns and web_streams while it listens, the counters that are not 0, and the login's
// figures that are not 0 (web_login_ok, web_login_failed, web_login_locked, web_sessions,
// web_login_ms: how long the last password check took; package S-01r).

// WebDeps wires the web server; a nil Listen leaves it out.
//
// Owner decision A (2026-11-28): the port is closed by default. It is opened only when both hold:
// nmb.conf asks for it ([web] enabled = true, read by speedconf with the speed keys at the start;
// the schema's default true is the full build's and is not applied here) and a login is
// configured (Login is not nil and Ready: the owner set a password with nmbd --web-password,
// package S-01r). Without one the port stays closed whatever the file says: an enabled = true is
// one warning line (web_refused_no_login, with the login file's reason code) and the record's web
// member says no_login. Neither path calls Listen: no socket is made, no bind is asked for.
type WebDeps struct {
	// UI loads the embedded Web UI (ui.Load). It is called only when the port is to open, so a
	// web that is off costs no heap for the UI's index.
	UI func() (*ui.UI, error)
	// Listen opens the port. It is called at the start and, after a failure, at later ticks.
	Listen func() (lite.Listener, error)
	// Login is the web UI's login (internal/web/login); nil: none.
	Login WebLogin
	// Settings is where the page's own speed settings live (package RT-WEB-2, webactions.go);
	// the zero value: none can be saved.
	Settings WebSettings
	// System is the root helper of the firmware update and the factory reset (package RTUI2,
	// websystem.go); nil: none (the general build).
	System SysHelper
	// outageHook is the general build's outage hand-off (outageweb.go); empty on the router.
	outageHook
}

// WebLogin is the login of S-01's router-minimum (package S-01r; roadmap 4.4A point 1, 6B.1):
// the web port opens only with one that is Ready (an owner password hash in place), and the
// server asks it for a session on every request but the login page, the login and the hashed
// files (lite.Auth; internal/web/lite TestEveryRouteNeedsSession holds that).
type WebLogin interface {
	Ready() bool
	lite.Auth
	// Stats are the login's figures for the record.
	Stats() lite.AuthStats
}

// loginReasoner is a WebLogin that can say why it is not ready (a code, never the file).
type loginReasoner interface{ FileReason() string }

// The web member's states while the port is not open by decision (not by a failure).
const (
	stateWebOff     = "off"      // nmb.conf does not ask for the port (the default)
	stateWebNoLogin = "no_login" // it asks, and there is no login: refused
	// stateWebStarting: allowed, and the server is not made yet (the records before startWeb)
	stateWebStarting = "starting"
	stateWebInternal = "internal" // the UI or the server could not be made
)

const (
	webRetry      = 30 * time.Second
	webCloseBound = time.Second
	stateWebOn    = "listening"
)

type webPart struct {
	srv       *lite.Server
	listen    func() (lite.Listener, error)
	listening bool
	reason    string // why the port is not open (a code), "" while it listens
	next      clock.Mono
	off       string // stateWebOff or stateWebNoLogin: not opened by decision ("" otherwise)
	allowed   bool   // decideWeb allowed the port
	login     WebLogin
	// act is the pages' actions (webactions.go; nil: none) and seen what the last settings read
	// said of root's switch and of the override
	act  *webActions
	seen webSeen
	// counted by the server's goroutines
	refused, busy, panics, bad, acceptFailed atomic.Int64
	broken                                   atomic.Bool
}

// decideWeb applies owner decision A before the status server starts, so no published record
// lacks the web member (round 3: the record of the start was made before the decision).
func (dm *daemon) decideWeb(d WebDeps) bool {
	if d.Listen == nil || d.UI == nil {
		return false
	}
	dm.web.allowed = dm.webAllowed(d.Login)
	if dm.web.allowed {
		dm.web.login = d.Login
		dm.webWarn()
	}
	return dm.web.allowed
}

// webWarn writes the line of a [web] actions word that is not off, test or all: once at the
// start, and once for each later change of root's file that has such a word, whoever read it
// (fix round 2, finding 11).
func (dm *daemon) webWarn() {
	if dm.web.allowed && dm.web.seen.takeWarn() {
		dm.log.emit(record{level: levelWarn, event: "web_actions_invalid", msg: "[web] actions is not off, test or all: the page's actions are off"})
	}
}

// startWeb makes the server and tries the port once, after decideWeb allowed it (WebDeps).
// Without a published status there is nothing to show and no server.
func (dm *daemon) startWeb(d WebDeps) {
	if dm.status.pub == nil || dm.startGeneral(d) {
		return
	}
	u, err := d.UI()
	if err != nil {
		dm.web.reason = stateWebInternal
		dm.publish("")
		return
	}
	pub := dm.status.pub
	src := lite.Source{
		Record: pub.Record,
		Watch: func() (<-chan []byte, func()) {
			sub := pub.Subscribe(2)
			return sub.C(), sub.Close
		},
	}
	if ow := dm.outage; ow != nil {
		src.Outages = func() lite.OutageList { return webOutages(ow.page(0, MaxOutageRows)) }
	}
	if p := dm.probe; p != nil && p.Data.Path != "" {
		src.History = (&historyGate{clk: dm.clock, data: p.Data}).Page
	}
	if store := dm.speed.store; store != nil {
		gate := &resultsGate{clk: dm.clock, read: func(before int64, limit int) (lite.ResultPage, error) { return webResults(store, before, limit) }}
		src.Results = gate.Page
	}
	cfg := lite.Config{Clock: dm.clock, UI: u, Source: src, Auth: d.Login, Notice: dm.web.count}
	if read := dm.speed.read; read != nil {
		dm.web.act = newWebActions(dm.clock, read, d.Settings, dm.jobRunner())
		dm.web.act.sys = newSysPart(d.System)
		cfg.Actions = dm.web.act
	}
	// the router's own settings through root's helper (RTUI3); without the helper's spool every
	// request answers unavailable
	cfg.Router = newRouterCfg(dm.clock, rcfgspool.Client{}.Ask)
	srv, err := lite.New(cfg)
	if err != nil {
		dm.web.reason = stateWebInternal
		dm.publish("")
		return
	}
	dm.web.srv, dm.web.listen = srv, d.Listen
	dm.webListen()
	dm.publish("") // the record of the start was made before the port was tried
}

// webAllowed applies owner decision A: the file must ask for the port and a login must be ready.
// A refusal of an asked-for port is one warning line.
func (dm *daemon) webAllowed(login WebLogin) bool {
	if !dm.speed.confSet || !dm.speed.conf.Web.Enabled {
		dm.web.off = stateWebOff
		return false
	}
	if login == nil || !login.Ready() {
		dm.web.off = stateWebNoLogin
		reason := "none"
		if r, ok := login.(loginReasoner); ok && r.FileReason() != "" {
			reason = r.FileReason()
		}
		dm.log.emit(record{level: levelWarn, event: "web_refused_no_login", msg: "web port asked for in the settings, not opened: no login is configured",
			values: []kv{{"reason", reason}}})
		return false
	}
	return true
}

// count is the server's Notice function: one atomic add, from any goroutine.
func (w *webPart) count(kind string) {
	switch kind {
	case lite.NoticeRefusedPeer:
		w.refused.Add(1)
	case lite.NoticeBusy:
		w.busy.Add(1)
	case lite.NoticePanic:
		w.panics.Add(1)
	case lite.NoticeAcceptFailed:
		w.acceptFailed.Add(1)
	default:
		w.bad.Add(1)
	}
}

// webListen opens the port and starts serving. A failure is one line when its reason changes;
// the next try is webRetry later (webTick).
func (dm *daemon) webListen() {
	w := &dm.web
	ln, err := w.listen()
	if err != nil {
		reason := string(statefile.ReasonOf(err))
		if reason == "" {
			reason = "listen_failed"
		}
		if reason != w.reason {
			dm.log.emit(record{level: levelWarn, event: "web_listen_failed", msg: "web port not open", values: []kv{{"reason", reason}}})
		}
		w.reason, w.next, dm.status.dirty = reason, dm.clock.Mono().Add(webRetry), true
		return
	}
	w.listening, w.reason, dm.status.dirty = true, "", true
	srv := w.srv
	// a listener that fails (or a panic of the accept loop) leaves the server marked broken: the
	// record says so, and the daemon measures on
	spawn(func() {
		if srv.Serve(ln) != nil {
			w.broken.Store(true)
		}
	}, func() { w.broken.Store(true) })
	dm.log.emit(record{level: levelInfo, event: "web_listen_ok", msg: "web port listening"})
}

// webTick tries the port again when a try is due, and takes the actions' share of the tick.
func (dm *daemon) webTick() {
	dm.generalTick()
	w := &dm.web
	if w.srv != nil && !w.listening && !dm.clock.Mono().Before(w.next) {
		dm.webListen()
	}
	dm.webWarn()
	dm.webAudit()
}

// webAudit writes the actions' queued audit lines (the logger is the loop's) and marks the
// record for the next tick while a test of the page is not done or something changed, so the
// page sees its test's progress at every tick instead of every third (brief D6).
func (dm *daemon) webAudit() {
	a := dm.web.act
	if a == nil {
		return
	}
	lines, dropped, dirty := a.tick()
	for _, l := range lines {
		dm.log.emit(l)
	}
	if dropped > 0 {
		dm.log.emit(record{level: levelWarn, event: "web_audit_dropped", msg: "web audit lines dropped", values: []kv{{"lines", dropped}}})
	}
	if dirty {
		dm.status.dirty = true
	}
}

// jobRunner is the runner for the actions; nil (the interface's) without one.
func (dm *daemon) jobRunner() jobRunner {
	if dm.speed.run == nil {
		return nil
	}
	return dm.speed.run
}

// stopWeb closes the server, waited for webCloseBound at most.
func (dm *daemon) stopWeb(until clock.Mono) {
	dm.stopGeneral(until)
	if srv := dm.web.srv; srv != nil {
		if !dm.bounded(srv.Close, dm.left(until, webCloseBound)) {
			dm.cutShort("web")
		}
		dm.webAudit() // the lines of the last actions
	}
}

// webMembers are the web server's members of the status record. Every record of a daemon whose
// web was decided carries the member (RT-WEB-1 verifier, entry condition of S-01r): off or
// no_login by decision, starting until startWeb made the server, the reason (internal) when it
// could not be made.
func (dm *daemon) webMembers() []status.Member {
	if m := dm.generalMembers(); m != nil {
		return m
	}
	w := &dm.web
	if w.srv == nil {
		switch {
		case w.off != "":
			return []status.Member{{Name: "web", Value: w.off}}
		case w.reason != "":
			return []status.Member{{Name: "web", Value: w.reason}}
		case w.allowed:
			return []status.Member{{Name: "web", Value: stateWebStarting}}
		}
		return nil
	}
	state := stateWebOn
	switch {
	case w.broken.Load():
		state = "broken"
	case !w.listening:
		state = w.reason
	}
	m := []status.Member{{Name: "web", Value: state}}
	if w.listening {
		conns, streams := w.srv.Conns()
		m = append(m, status.Member{Name: "web_conns", Value: int64(conns)}, status.Member{Name: "web_streams", Value: int64(streams)})
	}
	for _, c := range []struct {
		name string
		n    int64
	}{{"web_peer_refused", w.refused.Load()}, {"web_busy", w.busy.Load()}, {"web_bad_request", w.bad.Load()}, {"web_panic", w.panics.Load()},
		{"web_accept_failed", w.acceptFailed.Load()}} {
		if c.n > 0 {
			m = append(m, status.Member{Name: c.name, Value: min(c.n, maxFigure)})
		}
	}
	return append(append(m, w.loginMembers()...), w.actionMembers()...)
}

// actionMembers are what the page may do (web_actions: off, test, all), what became of its own
// settings (web_settings: speedconf's Override* states), both as the last settings read said,
// and the actions' counts.
func (w *webPart) actionMembers() []status.Member {
	if w.act == nil {
		return nil
	}
	actions, settings := w.seen.get()
	m := []status.Member{{Name: "web_actions", Value: actions}}
	if settings != "" {
		m = append(m, status.Member{Name: "web_settings", Value: settings})
	}
	return append(m, w.act.members()...)
}

// loginMembers are the login's figures that are not 0; never a password, a token or a peer.
func (w *webPart) loginMembers() []status.Member {
	if w.login == nil {
		return nil
	}
	st := w.login.Stats()
	var m []status.Member
	for _, c := range []struct {
		name string
		n    int64
	}{{"web_login_ok", st.OK}, {"web_login_failed", st.Failed}, {"web_login_locked", st.Locked}, {"web_sessions", int64(st.Sessions)},
		{"web_login_ms", st.LastHashMs}} {
		if c.n > 0 {
			m = append(m, status.Member{Name: c.name, Value: min(c.n, maxFigure)})
		}
	}
	return m
}

// webOutages turns a page of the outage list into the pages' form: the open outage first, then
// newest first.
func webOutages(p OutagePage) lite.OutageList {
	out := lite.OutageList{Store: p.Store, Rows: make([]lite.OutageRow, 0, len(p.Rows)+1)}
	rows := p.Rows
	if p.Open != nil {
		rows = append(slices.Clone(rows), *p.Open)
	}
	for i := len(rows) - 1; i >= 0; i-- {
		r := rows[i]
		out.Rows = append(out.Rows, lite.OutageRow{ID: r.ID, StartTS: r.StartTS, EndTS: r.EndTS, DurationMs: r.DurationMs,
			Cause: r.Cause, End: r.End, Clock: r.Clock, Lost: r.LostTimeout + r.LostUnsendable})
	}
	return out
}

// webResults gives the page of speed test rows below the id before (0: the newest), newest
// first. Ids grow by one, so the rows wanted are those after top-limit; rows the store no
// longer holds are simply not there, and an "older" page past the oldest row is empty.
func webResults(store *speedstore.Store, before int64, limit int) (lite.ResultPage, error) {
	top := store.LastID()
	if before > 0 {
		top = min(top, before-1)
	}
	if top <= 0 {
		return lite.ResultPage{}, nil
	}
	after := max(top-int64(limit), 0)
	page, err := store.Rows(after, limit)
	if err != nil {
		return lite.ResultPage{}, err
	}
	out := lite.ResultPage{More: after > 0}
	for i := len(page.Rows) - 1; i >= 0; i-- {
		if r := page.Rows[i]; r.ID <= top {
			out.Rows = append(out.Rows, webRow(r))
		}
	}
	return out, nil
}

// webRow keeps what the page shows of a row: no address of the box, its network or the server.
func webRow(r speedstore.Row) lite.ResultRow {
	row := lite.ResultRow{ID: r.ID, TS: r.TS, Trigger: r.Trigger, Status: r.Status, DownBps: r.DownBps, UpBps: r.UpBps, PingUs: r.PingUs, Engine: r.Engine}
	if r.ReasonCode != nil {
		row.Reason = *r.ReasonCode
	}
	if r.ServerName != nil {
		row.Server = *r.ServerName
	}
	return row
}
