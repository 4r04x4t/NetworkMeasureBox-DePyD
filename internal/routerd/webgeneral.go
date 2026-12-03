//go:build !router

package routerd

import (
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
	// Settings reads the settings fresh; nil: not read.
	Settings func() speedconf.Settings
	// Notice counts one of the server's events by kind (from any goroutine).
	Notice func(kind string)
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
	parts := GeneralParts{Clock: dm.clock, UI: u, Record: dm.status.pub.Record, Runner: dm.speed.run, Store: dm.speed.store,
		Settings: dm.speed.read, Notice: func(string) { g.notices.Add(1) }}
	srv, err := d.General(parts)
	if err != nil || srv == nil {
		dm.web.reason = stateWebInternal
		dm.publish("")
		return true
	}
	g.srv = srv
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
}

// generalMembers are the general server's members of the record: web (listening, broken or
// the reason the port is not open), web_conns, web_notices when not 0 and the login's figures.
// nil: the general server was not started (the router's members apply).
func (dm *daemon) generalMembers() []status.Member {
	g := dm.webDeps.gen
	if g == nil || g.srv == nil {
		return nil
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
	return append(m, dm.web.loginMembers()...)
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
