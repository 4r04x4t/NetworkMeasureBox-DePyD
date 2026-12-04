//go:build !router

package speed_test

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"nmb/internal/speed/budget"
	"nmb/internal/speed/runner"
	"nmb/internal/speedstore"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/web/api/speed"
	"nmb/internal/web/lite"
	"nmb/internal/web/login"
	"nmb/internal/web/server"
	"nmb/internal/web/ui"
)

func TestMain(m *testing.M) { host.Main(m) }

// The test bed: S-01g's real server on the fake clock, a made-up login with one live session,
// a fake runner and a fake speed store. Requests go through ServeHTTP (no socket).

// fakeAuth has one live session; it never sees a password in these tests.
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

// fakeRunner is M-04's runner as the area sees it; it records the order of its calls.
type fakeRunner struct {
	mu        sync.Mutex
	next      int64
	jobs      map[int64]*runner.JobView
	order     []int64
	running   int64 // the job holding the lock (0: none)
	submitErr error
	slowStop  bool // a cancel is asked but lands only with land
	calls     []string
	statusN   int
	engines   []string // the engines SubmitEngine was asked for
	paused    []runner.EnginePause
}

func newFakeRunner() *fakeRunner { return &fakeRunner{jobs: map[int64]*runner.JobView{}} }

func (f *fakeRunner) SubmitFrom(o budget.Origin) (int64, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "submit")
	if f.submitErr != nil {
		return 0, false, f.submitErr
	}
	if o != budget.OriginWeb {
		return 0, false, errors.New("not a web origin")
	}
	f.next++
	waits := f.running != 0
	v := &runner.JobView{ID: f.next, Class: "person", State: "queued"}
	if !waits {
		f.running, v.State, v.StartedTS = f.next, "running", runnerStartTS
	}
	f.jobs[f.next], f.order = v, append(f.order, f.next)
	f.calls = append(f.calls, "locked")
	return f.next, waits, nil
}

// Engines is the set the fake runner holds (iPerf3 and LibreSpeed, package M-04c).
func (f *fakeRunner) Engines() []string { return []string{"librespeed", "iperf3"} }

// SubmitEngine records the engine asked and submits like SubmitFrom.
func (f *fakeRunner) SubmitEngine(o budget.Origin, engine string) (int64, bool, error) {
	f.mu.Lock()
	f.engines = append(f.engines, engine)
	f.mu.Unlock()
	return f.SubmitFrom(o)
}

// schedule adds a scheduled job that holds the lock.
func (f *fakeRunner) schedule() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next++
	f.jobs[f.next] = &runner.JobView{ID: f.next, Class: "schedule", State: "running"}
	f.running = f.next
	return f.next
}

// finish ends a job with an outcome and reason.
func (f *fakeRunner) finish(id int64, outcome, reason string, rows ...runner.RowSummary) {
	f.mu.Lock()
	defer f.mu.Unlock()
	j := f.jobs[id]
	j.State, j.Outcome, j.Reason, j.Rows = "done", outcome, reason, rows
	if f.running == id {
		f.running = 0
	}
}

// runnerStartTS is the start time the fake runner gives a job that took the lock.
const runnerStartTS = 1_764_750_000_000

// Stop is the real runner's: id 0 cancels every job not done (scheduled ones too).
func (f *fakeRunner) Stop(id int64) []int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "stop")
	var out []int64
	for jid, j := range f.jobs {
		if j.State == "done" || id != 0 && jid != id {
			continue
		}
		if !f.slowStop {
			f.cancelLocked(jid)
		}
		out = append(out, jid)
	}
	return out
}

func (f *fakeRunner) cancelLocked(id int64) {
	j := f.jobs[id]
	j.State, j.Outcome, j.Reason = "done", "skipped", "cancelled"
	if f.running == id {
		f.running = 0
	}
}

// land ends a job whose cancel was asked.
func (f *fakeRunner) land(id int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelLocked(id)
}

func (f *fakeRunner) Job(id int64) (runner.JobView, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	j, ok := f.jobs[id]
	if !ok {
		return runner.JobView{}, false
	}
	return *j, true
}

func (f *fakeRunner) Status() runner.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statusN++
	return runner.Status{Running: f.running != 0, JobID: f.running}
}

func (f *fakeRunner) Paused() []runner.EnginePause {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]runner.EnginePause(nil), f.paused...)
}

func (f *fakeRunner) ClearPause(engine string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if engine != runner.ClearAll && engine != "librespeed" && engine != "iperf3" {
		return nil, runner.ErrNotInSet
	}
	out, keep := []string{}, f.paused[:0]
	for _, p := range f.paused {
		if engine == runner.ClearAll || p.Engine == engine {
			out = append(out, p.Engine)
		} else {
			keep = append(keep, p)
		}
	}
	f.paused = keep
	return out, nil
}

func (f *fakeRunner) setPaused(p ...runner.EnginePause) {
	f.mu.Lock()
	f.paused = p
	f.mu.Unlock()
}

func (f *fakeRunner) submits() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == "submit" {
			n++
		}
	}
	return n
}

// fakeRows is the speed store: rows by id, oldest first, pages of at most MaxPageRows.
type fakeRows struct {
	// onLastID runs once, outside the lock, right after the next LastID has read its answer: a
	// change made by another goroutine between two reads of the topic's poll.
	onLastID func()
	mu       sync.Mutex
	rows     []speedstore.Row
	err      error
	reads    int
}

func (f *fakeRows) add(rows ...speedstore.Row) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range rows {
		r.ID = f.lastLocked() + 1
		f.rows = append(f.rows, r)
	}
}

func (f *fakeRows) LastID() int64 {
	f.mu.Lock()
	hook := f.onLastID
	f.onLastID = nil
	id := f.lastLocked()
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	return id
}

func (f *fakeRows) lastLocked() int64 {
	if len(f.rows) == 0 {
		return 0
	}
	return f.rows[len(f.rows)-1].ID
}

func (f *fakeRows) Rows(after int64, limit int) (speedstore.Page, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	if f.err != nil {
		return speedstore.Page{}, f.err
	}
	if limit <= 0 || limit > speedstore.MaxPageRows {
		limit = speedstore.MaxPageRows
	}
	var out []speedstore.Row
	for _, r := range f.rows {
		if r.ID > after && len(out) < limit {
			out = append(out, r)
		}
	}
	more := len(out) > 0 && out[len(out)-1].ID < f.lastLocked()
	return speedstore.Page{Store: speedstore.PlaceMemory, Rows: out, More: more}, nil
}

func okRow(ts int64) speedstore.Row {
	d, u := int64(90_000_000), int64(20_000_000)
	return speedstore.Row{TS: ts, Trigger: "web", Status: "ok", Engine: "iperf3", DownBps: &d, UpBps: &u}
}

func statusRow(ts int64, status string) speedstore.Row {
	return speedstore.Row{TS: ts, Trigger: "schedule", Status: status, Engine: "iperf3"}
}

type bed struct {
	t      testing.TB
	clk    *fake.FakeClock
	run    *fakeRunner
	rows   *fakeRows
	engine string
	area   *speed.Area
	srv    *server.Server
	cookie string
	csrf   string
	audits []string
}

func newBed(t testing.TB) *bed {
	t.Helper()
	b := &bed{t: t, clk: fake.New(time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC), nil), run: newFakeRunner(),
		rows: &fakeRows{}, engine: "all"}
	raw := make([]byte, 32)
	_, _ = rand.Read(raw)
	b.cookie = base64.RawURLEncoding.EncodeToString(raw)
	area, err := speed.New(speed.Deps{Clock: b.clk, Runner: b.run, Rows: b.rows, Engine: func() string { return b.engine },
		Audit: func(ev string, names []string) { b.audits = append(b.audits, ev+":"+strings.Join(names, ",")) }})
	if err != nil {
		t.Fatal(err)
	}
	u, err := ui.Load()
	if err != nil {
		t.Fatal(err)
	}
	b.area = area
	b.srv, err = server.New(server.Config{Clock: b.clk, UI: u, Auth: fakeAuth{hex.EncodeToString(raw)},
		Health: func() string { return server.HealthOK }, Getuid: func() int { return 1000 }, Jobs: area})
	if err != nil {
		t.Fatal(err)
	}
	if err := area.Register(b.srv); err != nil {
		t.Fatal(err)
	}
	var s struct {
		CSRF string `json:"csrf"`
	}
	a := b.do("GET", "/api/auth/session", "")
	if err := json.Unmarshal(a.body, &s); err != nil || s.CSRF == "" {
		t.Fatalf("session: %d %s", a.status, a.body)
	}
	b.csrf = s.CSRF
	return b
}

type answer struct {
	status int
	header http.Header
	body   []byte
}

func (a answer) json(t testing.TB) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(a.body, &m); err != nil {
		t.Fatalf("body %q: %v", a.body, err)
	}
	return m
}

func (a answer) code(t testing.TB) string {
	t.Helper()
	e, _ := a.json(t)["error"].(map[string]any)
	c, _ := e["code"].(string)
	return c
}

// do sends one request with the session; the clock moves a second first so rate a has room.
func (b *bed) do(method, target, body string) answer {
	b.t.Helper()
	b.clk.Advance(time.Second)
	var r *http.Request
	if body != "" || method == "POST" {
		r = httptest.NewRequest(method, target, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, target, nil)
	}
	r.RemoteAddr = "127.0.0.1:40000"
	r.Host = "localhost"
	r.Header.Set("Cookie", server.CookieName+"="+b.cookie)
	if method == "POST" {
		r.Header.Set("X-NMB-CSRF", b.csrf)
	}
	local := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 80}
	r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, local))
	w := httptest.NewRecorder()
	b.srv.ServeHTTP(w, r)
	return answer{status: w.Code, header: w.Header(), body: w.Body.Bytes()}
}
