//go:build !router

package events_test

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
	"strings"
	"sync"
	"testing"
	"time"

	"nmb/internal/export"
	"nmb/internal/probe/outage"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/web/api/events"
	"nmb/internal/web/lite"
	"nmb/internal/web/login"
	"nmb/internal/web/server"
	"nmb/internal/web/ui"
)

func TestMain(m *testing.M) { host.Main(m) }

// The test bed: S-01g's real server on the fake clock, a made-up login with one live session,
// and a fake outage list in routerd's paging shape. Requests go through ServeHTTP (no socket).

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

// fakeOutages is routerd's outage list: closed rows by id, the open one, pages of limit.
type fakeOutages struct {
	mu     sync.Mutex
	rows   []outage.Row
	open   *outage.Row
	nextID int64
	reads  int
}

const baseTS = int64(1_780_000_000_000)

// close adds a closed outage of the given cause starting at ts.
func (f *fakeOutages) close(ts int64, cause string) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	f.rows = append(f.rows, outage.Row{ID: f.nextID, StartTS: ts, EndTS: ts + 5000, DurationMs: 5000,
		DurationSrc: "mono", Cause: cause})
	return f.nextID
}

// closeMarked adds a closed outage timed on an unsynced clock across which the clock stepped.
func (f *fakeOutages) closeMarked(ts int64) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	f.rows = append(f.rows, outage.Row{ID: f.nextID, StartTS: ts, EndTS: ts + 5000, DurationMs: 5000,
		DurationSrc: "wall_uncertain", Cause: "all_targets_lost", Clock: outage.ClockUnsynced, ClockStep: true})
	return f.nextID
}

// openOne opens an outage at ts (no id yet in routerd's list: the reader fills the next one).
func (f *fakeOutages) openOne(ts int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.open = &outage.Row{StartTS: ts, Cause: "all_targets_lost", Clock: outage.ClockUnsynced}
}

// closeOpen closes the open outage with the id it was shown with.
func (f *fakeOutages) closeOpen(end int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o := *f.open
	f.open = nil
	f.nextID++
	o.ID, o.EndTS, o.DurationMs, o.DurationSrc = f.nextID, end, end-o.StartTS, "mono"
	f.rows = append(f.rows, o)
}

func (f *fakeOutages) read(after int64, limit int) events.OutagePage {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	p := events.OutagePage{Rows: []outage.Row{}}
	for _, r := range f.rows {
		if r.ID <= after {
			continue
		}
		if len(p.Rows) == limit {
			p.More = true
			return p
		}
		p.Rows = append(p.Rows, r)
	}
	if f.open != nil {
		o := *f.open
		o.ID = f.nextID + 1
		p.Open = &o
	}
	return p
}

// v2Source stands in for C-02's pager: cursor version v2, records the key it was given.
type v2Source struct {
	mu  sync.Mutex
	got export.Key
}

func (*v2Source) CursorVersion() string { return "v2" }
func (s *v2Source) Next(_ context.Context, before export.Key, _ int, _ events.Filter) (events.Page, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.got = before
	return events.Page{Events: []events.Event{}}, nil
}

type bed struct {
	t      testing.TB
	clk    *fake.FakeClock
	out    *fakeOutages
	src    *events.FileSource
	srv    *server.Server
	cookie string
}

func newBed(t testing.TB) *bed {
	t.Helper()
	b := &bed{t: t, clk: fake.New(time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC), nil), out: &fakeOutages{},
		src: events.NewFileSource()}
	b.src.Attach(b.out.read)
	b.srv = newServer(t, b.clk, &b.cookie)
	if err := events.Register(b.srv, events.Deps{Source: b.src}); err != nil {
		t.Fatal(err)
	}
	return b
}

func newServer(t testing.TB, clk *fake.FakeClock, cookie *string) *server.Server {
	t.Helper()
	raw := make([]byte, 32)
	_, _ = rand.Read(raw)
	*cookie = base64.RawURLEncoding.EncodeToString(raw)
	u, err := ui.Load()
	if err != nil {
		t.Fatal(err)
	}
	srv, err := server.New(server.Config{Clock: clk, UI: u, Auth: fakeAuth{hex.EncodeToString(raw)},
		Health: func() string { return server.HealthOK }, Getuid: func() int { return 1000 }})
	if err != nil {
		t.Fatal(err)
	}
	return srv
}

type answer struct {
	status int
	body   []byte
}

type listAnswer struct {
	Events     []events.Event `json:"events"`
	NextCursor *string        `json:"next_cursor"`
	Error      *struct {
		Code   string         `json:"code"`
		Params map[string]any `json:"params"`
		Issues []struct {
			Field string `json:"field"`
			Code  string `json:"code"`
		} `json:"issues"`
	} `json:"error"`
}

func (a answer) list(t testing.TB) listAnswer {
	t.Helper()
	var l listAnswer
	if err := json.Unmarshal(a.body, &l); err != nil {
		t.Fatalf("body %q: %v", a.body, err)
	}
	return l
}

// code is the error code of a refusal ("" on success).
func (a answer) code(t testing.TB) string {
	t.Helper()
	if l := a.list(t); l.Error != nil {
		return l.Error.Code
	}
	return ""
}

// get sends one GET with the session; the clock moves a second first so rate r has room.
func (b *bed) get(target string) answer {
	b.t.Helper()
	return get(b.srv, b.clk, b.cookie, target)
}

func get(srv *server.Server, clk *fake.FakeClock, cookie, target string) answer {
	clk.Advance(time.Second)
	path, query, _ := strings.Cut(target, "?")
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.URL.RawQuery = query // as the client sent it, even when not a valid request line
	r.RemoteAddr = "127.0.0.1:40000"
	r.Host = "localhost"
	r.Header.Set("Cookie", server.CookieName+"="+cookie)
	local := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 80}
	r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, local))
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, r)
	return answer{status: w.Code, body: w.Body.Bytes()}
}

// cursorOf is a cursor text built by hand (what a client could send).
func cursorOf(text string) string { return base64.RawURLEncoding.EncodeToString([]byte(text)) }

// walk pages through the list with query q, returning every event id and the pages read.
func (b *bed) walk(q string) (ids []int64, pages int) {
	b.t.Helper()
	cursor := ""
	for pages = 1; pages < 1000; pages++ {
		target := "/api/events?" + q
		if cursor != "" {
			target += "&cursor=" + cursor
		}
		a := b.get(target)
		if a.status != http.StatusOK {
			b.t.Fatalf("%s: %d %s", target, a.status, a.body)
		}
		l := a.list(b.t)
		for _, e := range l.Events {
			ids = append(ids, e.ID)
		}
		if l.NextCursor == nil {
			return ids, pages
		}
		cursor = *l.NextCursor
	}
	b.t.Fatal("the cursor never ended")
	return nil, 0
}
