//go:build !router

package routerd

import (
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/speed/runner"
	"nmb/internal/speedstore"
	"nmb/internal/statefile"
	"nmb/internal/status"
	"nmb/internal/web/lite"
	"nmb/internal/web/ui"
)

// The general build's web server (package S-02w): when WebDeps.General is set, the daemon serves
// the general web server (internal/web/server with the API areas and the general Web UI, built
// by internal/fulld) in place of the router's lite page. The decision of the port (owner
// decision A: [web] enabled = true and a login that is Ready) is the router's (decideWeb); what
// differs is the server that is made, its members in the record, and the login's hourly notice.
// The router build compiles outageweb_router.go instead, so the router binary links none of it.

// GeneralParts are what the daemon gives the general web server's builder once its status,
// probe and speed foundation started. A part the daemon does not have is nil.
type GeneralParts struct {
	Clock clock.Clock
	// UI is the general Web UI (WebDeps.UI, loaded only when the port is to open).
	UI *ui.UI
	// Record is the published status record (status.Publisher.Record).
	Record func() ([]byte, error)
	// Runner is the speed-test runner; nil: none.
	Runner *runner.Runner
	// Store is the speed result store; nil: none.
	Store *speedstore.Store
	// History is the history database's sink the daemon opened (package S-02x); nil: none.
	History HistorySink
	// Settings reads the settings fresh; nil: not read.
	Settings func() speedconf.Settings
	// Notice counts one of the server's events by kind (from any goroutine).
	Notice func(kind string)
	// Audit writes one line of the settings area (event and the API names changed, never a
	// value), from any goroutine: the line is queued for the loop.
	Audit func(event string, names []string)
	// Warn writes one warning line with a reason code (from any goroutine; queued for the loop
	// as Audit is): the server's parts say a fault the owner must see, such as an address table
	// that cannot be read.
	Warn func(event, msg, reason string)
}

// GeneralServer is the server the builder made: the daemon serves it on its listener, asks it
// for its open connections and closes it at the stop.
type GeneralServer interface {
	Serve(ln lite.Listener) error
	Close()
	OpenConns() int
}

// generalHook is the general build's part of WebDeps (embedded through outageHook).
type generalHook struct {
	// General builds the general web server; nil: the router's lite page is served.
	General func(GeneralParts) (GeneralServer, error)
	// LoginState is the record member web_login_source (default, own, root,
	// refused:<reason>); nil: no member.
	LoginState func() string
	// LoginNotice is asked once per tick with the time since the start; a non-empty event is
	// written as one warning line (S-01h D5(c): web_default_login, hourly while the factory
	// login is active).
	LoginNotice func(since time.Duration) (event, msg string)
	// TrustRefused is why [web] trusted_interfaces gave no list (a speedconf.Trusted* code;
	// "": none): one warning line when the server is made, so a list that is ignored is said.
	TrustRefused string
	// NetMembers are the record's members of the general build's link watcher (N-01b:
	// net_watch, net_links, net_resyncs, net_events), whether or not the web port is open; nil:
	// none.
	NetMembers func() []status.Member
	// gen is the running general server's state (set by startGeneral; never by the wiring).
	gen *generalWeb
}

// generalWeb is the state of the general server while the daemon runs.
type generalWeb struct {
	srv       GeneralServer
	listen    func() (lite.Listener, error)
	listening bool
	reason    string
	next      clock.Mono
	start     clock.Mono
	notices   atomic.Int64
	broken    atomic.Bool
	// audits are the settings area's lines waiting for the loop (at most maxAudits)
	auditMu sync.Mutex
	audits  []record
	dropped int64
}

// maxAudits bounds the queued audit lines between two ticks.
const maxAudits = 32

// audit queues one line of the settings area: its event and the names, joined; never a value.
func (g *generalWeb) audit(event string, names []string) {
	g.auditMu.Lock()
	defer g.auditMu.Unlock()
	if len(g.audits) >= maxAudits {
		g.dropped++
		return
	}
	g.audits = append(g.audits, record{level: levelInfo, event: event, msg: "web settings changed",
		values: []kv{{"keys", strings.Join(names, ",")}}})
}

// warn queues one warning line with its reason, as audit does.
func (g *generalWeb) warn(event, msg, reason string) {
	g.auditMu.Lock()
	defer g.auditMu.Unlock()
	if len(g.audits) >= maxAudits {
		g.dropped++
		return
	}
	g.audits = append(g.audits, record{level: levelWarn, event: event, msg: msg, values: []kv{{"reason", reason}}})
}

// takeAudits gives the queued lines and the count of dropped ones, and empties the queue.
func (g *generalWeb) takeAudits() ([]record, int64) {
	g.auditMu.Lock()
	defer g.auditMu.Unlock()
	out, n := g.audits, g.dropped
	g.audits, g.dropped = nil, 0
	return out, n
}

// Write replaces the web page's override file (the general build's settings area, S-02d).
func (w WebSettings) Write(data []byte) error {
	_, err := w.use(fileWrite, data)
	return err
}

// Remove deletes the override file; a missing file is no error.
func (w WebSettings) Remove() error {
	_, err := w.use(fileRemove, nil)
	return err
}

// startGeneral makes and starts the general server when the wiring asks for it; false: the
// router's lite page is to be served.
func (dm *daemon) startGeneral(d WebDeps) bool {
	if d.General == nil {
		return false
	}
	g := &generalWeb{listen: d.Listen, start: dm.clock.Mono()}
	dm.webDeps.gen = g
	u, err := d.UI()
	if err != nil {
		dm.web.reason = stateWebInternal
		dm.publish("")
		return true
	}
	parts := GeneralParts{Clock: dm.clock, UI: u, Record: dm.status.pub.Record, Runner: dm.speed.run, Store: dm.speed.store, History: dm.hist,
		Settings: dm.speed.read, Notice: func(string) { g.notices.Add(1) }, Audit: g.audit, Warn: g.warn}
	srv, err := d.General(parts)
	if err != nil || srv == nil {
		dm.web.reason = stateWebInternal
		dm.publish("")
		return true
	}
	g.srv = srv
	if d.TrustRefused != "" {
		dm.log.emit(record{level: levelWarn, event: "web_trusted_interfaces_refused",
			msg: "[web] trusted_interfaces not taken: only the loopback is trusted", values: []kv{{"reason", d.TrustRefused}}})
	}
	dm.generalListen()
	dm.publish("")
	return true
}

// generalListen opens the port and starts serving, as webListen does for the lite page.
func (dm *daemon) generalListen() {
	g := dm.webDeps.gen
	ln, err := g.listen()
	if err != nil {
		reason := string(statefile.ReasonOf(err))
		if reason == "" {
			reason = "listen_failed"
		}
		if reason != g.reason {
			dm.log.emit(record{level: levelWarn, event: "web_listen_failed", msg: "web port not open", values: []kv{{"reason", reason}}})
		}
		g.reason, g.next, dm.status.dirty = reason, dm.clock.Mono().Add(webRetry), true
		return
	}
	g.listening, g.reason, dm.status.dirty = true, "", true
	srv := g.srv
	spawn(func() {
		if srv.Serve(ln) != nil {
			g.broken.Store(true)
		}
	}, func() { g.broken.Store(true) })
	dm.log.emit(record{level: levelInfo, event: "web_listen_ok", msg: "web port listening"})
}

// generalTick tries the port again when a try is due and writes the login's notice when due.
func (dm *daemon) generalTick() {
	g := dm.webDeps.gen
	if g == nil {
		return
	}
	if g.srv != nil && !g.listening && !dm.clock.Mono().Before(g.next) {
		dm.generalListen()
	}
	lines, dropped := g.takeAudits()
	for _, l := range append(lines, dm.notes.take()...) {
		dm.log.emit(l)
	}
	if dropped > 0 {
		dm.log.emit(record{level: levelWarn, event: "web_audit_dropped", msg: "web audit lines dropped", values: []kv{{"lines", dropped}}})
	}
	if ask := dm.webDeps.LoginNotice; ask != nil {
		if event, msg := ask(dm.clock.Mono().Sub(g.start)); event != "" {
			dm.log.emit(record{level: levelWarn, event: event, msg: msg})
		}
	}
}

// stopGeneral closes the general server, waited for webCloseBound at most.
func (dm *daemon) stopGeneral(until clock.Mono) {
	g := dm.webDeps.gen
	if g == nil || g.srv == nil {
		return
	}
	if !dm.bounded(g.srv.Close, dm.left(until, webCloseBound)) {
		dm.cutShort("web")
	}
	lines, _ := g.takeAudits() // the lines of the last saves
	for _, l := range lines {
		dm.log.emit(l)
	}
}

// generalMembers are the general server's members of the record: web (listening, broken or
// the reason the port is not open), web_conns, web_notices when not 0 and the login's figures.
// nil: the general server was not started (the router's members apply).
func (dm *daemon) generalMembers() []status.Member {
	var net []status.Member
	if f := dm.webDeps.NetMembers; f != nil {
		net = f()
	}
	g := dm.webDeps.gen
	if g == nil || g.srv == nil {
		return net
	}
	state := stateWebOn
	switch {
	case g.broken.Load():
		state = "broken"
	case !g.listening:
		state = g.reason
	}
	m := []status.Member{{Name: "web", Value: state}}
	if g.listening {
		m = append(m, status.Member{Name: "web_conns", Value: int64(g.srv.OpenConns())})
	}
	if n := g.notices.Load(); n > 0 {
		m = append(m, status.Member{Name: "web_notices", Value: min(n, maxFigure)})
	}
	return append(append(m, dm.web.loginMembers()...), net...)
}

// webLoginMember is the record member of S-01h D5(c) whatever the port's state; nil without
// LoginState. Its name is web_login_source, not web_login: the record's redaction reads a name
// ending in "login" as personal (internal/redact, personalNames) and would print its value as
// [REDACTED_PERSONAL]. nmbd --status adds web_login from its own reading (fulld.StatusDeps).
func (dm *daemon) webLoginMember() []status.Member {
	if st := dm.webDeps.LoginState; st != nil {
		return []status.Member{{Name: "web_login_source", Value: st()}}
	}
	return nil
}
