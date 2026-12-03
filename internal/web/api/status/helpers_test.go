//go:build !router

package status

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync"
	"testing"
	"time"

	"nmb/internal/probe/engine"
	"nmb/internal/probe/minute"
	"nmb/internal/probe/outage"
	"nmb/internal/speed/runner"
	"nmb/internal/speedstore"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/web/lite"
	"nmb/internal/web/login"
	"nmb/internal/web/server"
	"nmb/internal/web/ui"
)

func TestMain(m *testing.M) { host.Main(m) }

// The test bed: S-01g's real server on the fake clock, a made-up login with one live session,
// counting fakes for every source. Requests go through ServeHTTP (no socket).

type fakeAuth struct{ token string }

func (f fakeAuth) Check(t string) bool { return t == f.token }
func (fakeAuth) Login(netip.Addr, []byte) lite.LoginAnswer {
	return lite.LoginAnswer{Result: lite.LoginFailed}
}
func (fakeAuth) Logout(string) {}
func (fakeAuth) Confirm(netip.Addr, string, []byte) lite.LoginAnswer {
	return lite.LoginAnswer{Result: lite.LoginFailed}
}
func (f fakeAuth) Left(t string) (time.Duration, bool) { return time.Hour, t == f.token }

// The general login's methods (package S-01h), fail closed: no default, no must-change, no change.
func (fakeAuth) LoginFrom(netip.Addr, []byte, bool) lite.LoginAnswer {
	return lite.LoginAnswer{Result: lite.LoginFailed}
}
func (fakeAuth) MustChange(string) bool { return false }
func (fakeAuth) Source() login.Source   { return login.SourceRefused }
func (fakeAuth) Change(netip.Addr, string, []byte, []byte, bool) login.ChangeAnswer {
	return login.ChangeAnswer{}
}

// counts are the calls the sources saw.
type counts struct {
	mu                                       sync.Mutex
	line, probe, outages, runner, rows, last int
}

func (c *counts) add(p *int) {
	c.mu.Lock()
	*p++
	c.mu.Unlock()
}

func (c *counts) total() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.line + c.probe + c.outages + c.runner + c.rows + c.last
}

// fakeRows is the speed store.
type fakeRows struct {
	c    *counts
	mu   sync.Mutex
	rows []speedstore.Row
	err  error
}

func (f *fakeRows) add(rows ...speedstore.Row) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range rows {
		r.ID = int64(len(f.rows)) + 1
		f.rows = append(f.rows, r)
	}
}

func (f *fakeRows) LastID() int64 {
	f.c.add(&f.c.last)
	f.mu.Lock()
	defer f.mu.Unlock()
	return int64(len(f.rows))
}

func (f *fakeRows) Rows(after int64, limit int) (speedstore.Page, error) {
	f.c.add(&f.c.rows)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return speedstore.Page{}, f.err
	}
	var out []speedstore.Row
	for _, r := range f.rows {
		if r.ID > after && len(out) < limit {
			out = append(out, r)
		}
	}
	more := len(out) > 0 && out[len(out)-1].ID < int64(len(f.rows))
	return speedstore.Page{Store: speedstore.PlaceMemory, Rows: out, More: more}, nil
}

// probe is the fake probe: targets and their latest minutes.
type probe struct {
	mu      sync.Mutex
	targets []engine.TargetReading
	line    string
	outages []outage.Row
	open    *outage.Row
}

func (p *probe) set(i int, s minute.Summary) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s.Target = i
	p.targets[i].Last, p.targets[i].HasLast = s, true
}

// tick gives every target one full minute ending before wall (rtt in µs).
func (p *probe) tick(wallMs int64, sent, lost int, rtt uint32) {
	for i := range p.targets {
		p.set(i, minute.Summary{Minute: wallMs/minuteMs - 1, Sent: sent, Lost: lost, LostTimeout: lost,
			HasRTT: sent > lost, Min: rtt, Avg: rtt, Max: rtt, P95: rtt, HasJitter: sent > lost, Jitter: 100})
	}
}

type bed struct {
	t      testing.TB
	clk    *fake.FakeClock
	c      *counts
	rows   *fakeRows
	pr     *probe
	st     runner.Status
	health string
	view   *View
	srv    *server.Server
	cookie string
}

// newBed makes the view with every source; attach false: no routerd feed yet.
func newBed(t testing.TB, targets int, attach bool) *bed {
	t.Helper()
	c := &counts{}
	b := &bed{t: t, clk: fake.New(time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC), nil), c: c,
		rows: &fakeRows{c: c}, pr: &probe{}, health: server.HealthOK}
	for i := range targets {
		b.pr.targets = append(b.pr.targets, engine.TargetReading{Addr: netip.AddrFrom4([4]byte{192, 0, 2, byte(i + 1)})})
	}
	v, err := New(Deps{Clock: b.clk, Health: func() string { return b.health }, Version: "0.4.0-test",
		Model: "Raspberry Pi 4 Model B", Runner: func() runner.Status { c.add(&c.runner); return b.st }, Rows: b.rows})
	if err != nil {
		t.Fatal(err)
	}
	b.view = v
	if attach {
		b.attach()
	}
	raw := make([]byte, 32)
	_, _ = rand.Read(raw)
	b.cookie = base64.RawURLEncoding.EncodeToString(raw)
	u, err := ui.Load()
	if err != nil {
		t.Fatal(err)
	}
	b.srv, err = server.New(server.Config{Clock: b.clk, UI: u, Auth: fakeAuth{hex.EncodeToString(raw)},
		Health: func() string { return b.health }, Getuid: func() int { return 1000 }})
	if err != nil {
		t.Fatal(err)
	}
	if err := v.Register(b.srv); err != nil {
		t.Fatal(err)
	}
	return b
}

// attach hands the fake feed and outage list over, as routerd does at its start.
func (b *bed) attach() {
	p, c := b.pr, b.c
	b.view.Attach(Feed{
		Line: func() string { c.add(&c.line); p.mu.Lock(); defer p.mu.Unlock(); return p.line },
		Probe: func() []engine.TargetReading {
			c.add(&c.probe)
			p.mu.Lock()
			defer p.mu.Unlock()
			return append([]engine.TargetReading(nil), p.targets...)
		},
	})
	b.view.AttachOutages(func(after int64, limit int) OutagePage {
		c.add(&c.outages)
		p.mu.Lock()
		defer p.mu.Unlock()
		var out OutagePage
		for _, r := range p.outages {
			if r.ID > after && len(out.Rows) < limit {
				out.Rows = append(out.Rows, r)
			}
		}
		if p.open != nil {
			o := *p.open
			out.Open = &o
		}
		return out
	})
}

// step moves the clock a second and steps the view.
func (b *bed) step() {
	b.clk.Advance(time.Second)
	b.view.Step()
}

type answer struct {
	status int
	body   []byte
}

func (a answer) obj(t testing.TB) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(a.body, &m); err != nil {
		t.Fatalf("body %q: %v", a.body, err)
	}
	return m
}

// get sends GET target with the session.
func (b *bed) get(target string) answer {
	b.t.Helper()
	b.clk.Advance(time.Second) // rate r has room; only the view's Step does work
	r := httptest.NewRequest(http.MethodGet, target, nil)
	r.RemoteAddr = "127.0.0.1:40000"
	r.Host = "localhost"
	r.Header.Set("Cookie", server.CookieName+"="+b.cookie)
	local := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 80}
	r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, local))
	w := httptest.NewRecorder()
	b.srv.ServeHTTP(w, r)
	return answer{status: w.Code, body: w.Body.Bytes()}
}

// status is GET /api/status as a map, 200 required.
func (b *bed) status() map[string]any {
	b.t.Helper()
	a := b.get("/api/status")
	if a.status != 200 {
		b.t.Fatalf("status.get: %d %s", a.status, a.body)
	}
	return a.obj(b.t)
}

func okRow(ts int64) speedstore.Row {
	d, u, p := int64(93_450_000), int64(9_120_000), int64(8100)
	return speedstore.Row{TS: ts, Trigger: "web", Status: "ok", Engine: "iperf3", DownBps: &d, UpBps: &u, PingUs: &p}
}

func statusRow(ts int64, status string) speedstore.Row {
	return speedstore.Row{TS: ts, Trigger: "schedule", Status: status, Engine: "iperf3"}
}
