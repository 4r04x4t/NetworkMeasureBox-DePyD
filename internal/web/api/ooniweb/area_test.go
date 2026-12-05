//go:build !router

package ooniweb_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nmb/internal/ooni"
	"nmb/internal/oonisvc"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/websrv"
	area "nmb/internal/web/api/ooniweb"
	"nmb/internal/web/server"
)

func TestMain(m *testing.M) { host.Main(m) }

const (
	password   = "correct horse battery"
	hashRounds = 10000
)

type bed struct {
	t      *testing.T
	clk    *fake.FakeClock
	srv    *server.Server
	peer   string
	asked  []oonisvc.Request
	answer oonisvc.Response
	noSvc  bool
	ok     bool
	upload bool
	runs   []ooni.Run
	ms     []ooni.Measurement
	reads  int                           // report files read
	stored map[string][]ooni.Measurement // the history store's table
	follow []string
	audits []string
	cookie string
	csrf   string
}

func newBed(t *testing.T) *bed {
	b := &bed{t: t, clk: fake.New(time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC), nil), peer: "127.0.0.1:40000"}
	b.srv = websrv.General(t, b.clk, password, hashRounds)
	a, err := area.New(area.Deps{
		Consent: func() (ooni.Consent, bool) { return ooni.Consent{Upload: b.upload}, b.ok },
		Next:    func() (time.Time, bool) { return time.Date(2026, 12, 6, 3, 30, 0, 0, time.UTC), true },
		Ask: func(req oonisvc.Request) (oonisvc.Response, error) {
			b.asked = append(b.asked, req)
			if b.noSvc {
				return oonisvc.Response{}, oonisvc.ErrNoService
			}
			return b.answer, nil
		},
		Reports: b, Stored: bedStore{b}, Started: func(id string) { b.follow = append(b.follow, id) },
		Audit: func(e string, n []string) { b.audits = append(b.audits, e+":"+strings.Join(n, ",")) }})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Register(b.srv); err != nil {
		t.Fatal(err)
	}
	return b
}

func (b *bed) signIn() {
	a := b.do("POST", "/api/auth/login", `{"username":"admin","password":"`+password+`"}`, true)
	if a.Code != 200 {
		b.t.Fatalf("login: %d %s", a.Code, a.Body)
	}
	var s struct {
		CSRF string `json:"csrf"`
	}
	_ = json.Unmarshal(a.Body.Bytes(), &s)
	b.csrf = s.CSRF
	b.cookie, _, _ = strings.Cut(strings.TrimPrefix(a.Header().Get("Set-Cookie"), server.CookieName+"="), ";")
}

func (b *bed) do(method, target, body string, withCSRF bool) *httptest.ResponseRecorder {
	b.clk.Advance(11 * time.Second)
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	if method == "POST" {
		r.Header.Set("Content-Type", "application/json")
		if withCSRF {
			r.Header.Set("X-NMB-CSRF", b.csrf)
		}
	}
	r.RemoteAddr, r.Host = b.peer, "localhost"
	if b.cookie != "" {
		r.Header.Set("Cookie", server.CookieName+"="+b.cookie)
	}
	local := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 80}
	r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, local))
	w := httptest.NewRecorder()
	b.srv.ServeHTTP(w, r)
	return w
}

func errCode(w *httptest.ResponseRecorder) string {
	var m struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &m)
	return m.Error.Code
}

func (b *bed) Runs(int) ([]ooni.Run, error) { return b.runs, nil }

func (b *bed) Measurements(ooni.Run) ([]ooni.Measurement, error) { b.reads++; return b.ms, nil }

// bedStore is the bed's history store.
type bedStore struct{ b *bed }

func (s bedStore) Measurements(_ context.Context, run string) ([]ooni.Measurement, bool, error) {
	ms, ok := s.b.stored[run]
	return ms, ok, nil
}

func (s bedStore) Fill(_ context.Context, run ooni.Run, ms []ooni.Measurement) error {
	if s.b.stored == nil {
		s.b.stored = map[string][]ooni.Measurement{}
	}
	s.b.stored[run.ID] = ms
	return nil
}

// The results come from the history store: a run not stored is read from its reports once and
// stored; a stored run is not read from the reports again (even when they are gone).
func TestResultsFromStore(t *testing.T) {
	b := signed(t)
	b.runs = []ooni.Run{{ID: "20261204T100000Z", Groups: []string{"websites"}, Outcome: ooni.RunOK},
		{ID: "20261203T100000Z", Groups: []string{"im"}, Outcome: ooni.RunOK}}
	b.stored = map[string][]ooni.Measurement{"20261203T100000Z": {{Test: "signal", Outcome: ooni.OutcomeAnomaly, Category: "tcp"}}}
	b.ms = []ooni.Measurement{{Test: "web_connectivity", Outcome: ooni.OutcomeOK}}
	if w := b.do("GET", "/api/ooni/results", "", false); w.Code != 200 || !strings.Contains(w.Body.String(), `"tcp":1`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if b.reads != 1 || len(b.stored["20261204T100000Z"]) != 1 {
		t.Fatalf("reads %d, stored %v", b.reads, b.stored)
	}
	b.ms = nil
	if w := b.do("GET", "/api/ooni/measurement?run=20261204T100000Z", "", false); !strings.Contains(w.Body.String(), `"web_connectivity"`) || b.reads != 1 {
		t.Fatalf("reads %d %s", b.reads, w.Body)
	}
}

func signed(t *testing.T) *bed {
	b := newBed(t)
	b.signIn()
	return b
}

// TestRunNeedsConsent: without the owner's valid consent nothing is asked of the runner.
func TestRunNeedsConsent(t *testing.T) {
	b := signed(t)
	if w := b.do("POST", "/api/ooni/run", `{}`, true); w.Code != http.StatusConflict || errCode(w) != "terms_required" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	for _, r := range b.asked {
		if r.Op == oonisvc.OpRun {
			t.Fatal("a run was asked without consent")
		}
	}
}

// TestRunUploadFromConsent: the weekly groups without a group; -n unless the upload consent
// (the request cannot set it); the run is followed and audited.
func TestRunUploadFromConsent(t *testing.T) {
	b := signed(t)
	b.ok, b.answer = true, oonisvc.Response{RunID: "20261204T100000Z"}
	if w := b.do("POST", "/api/ooni/run", `{"upload":true}`, true); w.Code != http.StatusBadRequest {
		t.Fatalf("an upload member was taken: %d", w.Code)
	}
	if w := b.do("POST", "/api/ooni/run", `{}`, true); w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	last := b.asked[len(b.asked)-1]
	if last.Op != oonisvc.OpRun || last.Upload || strings.Join(last.Groups, ",") != "websites,im,middlebox" {
		t.Fatalf("%+v", last)
	}
	b.upload = true
	b.do("POST", "/api/ooni/run", `{"group":"circumvention"}`, true)
	if last = b.asked[len(b.asked)-1]; !last.Upload || strings.Join(last.Groups, ",") != "circumvention" {
		t.Fatalf("%+v", last)
	}
	if len(b.follow) != 2 || len(b.audits) != 2 {
		t.Fatalf("%v %v", b.follow, b.audits)
	}
}

func TestRunRefusals(t *testing.T) {
	b := signed(t)
	b.ok, b.answer = true, oonisvc.Response{RunID: "20261204T100000Z"}
	for body, code := range map[string]int{
		`{"group":"performance"}`: 400, `{"group":"im","url":"https://example.com/"}`: 400,
		`{"group":"websites","url":"https://192.168.1.1/"}`: 400, `{"group":"websites","url":"-o/etc/x"}`: 400,
		`{"group":"websites","url":"https://example.com/ --x"}`: 400,
	} {
		if w := b.do("POST", "/api/ooni/run", body, true); w.Code != code {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	if w := b.do("POST", "/api/ooni/run", `{}`, false); w.Code != http.StatusForbidden {
		t.Fatalf("no CSRF: %d", w.Code)
	}
	for _, r := range b.asked {
		if r.Op == oonisvc.OpRun {
			t.Fatalf("a refused request reached the runner: %+v", r)
		}
	}
	if w := b.do("POST", "/api/ooni/run", `{"group":"websites","url":"example.com/a"}`, true); w.Code != http.StatusAccepted ||
		b.asked[len(b.asked)-1].URL != "https://example.com/a" {
		t.Fatalf("%d %+v", w.Code, b.asked)
	}
	b.answer = oonisvc.Response{Refused: "busy"}
	if w := b.do("POST", "/api/ooni/run", `{}`, true); errCode(w) != "busy" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	b.noSvc = true
	if w := b.do("POST", "/api/ooni/run", `{}`, true); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("%d", w.Code)
	}
}

func TestOwnerOnly(t *testing.T) {
	b := newBed(t)
	for _, p := range []string{"/api/ooni/status", "/api/ooni/results", "/api/ooni/measurement?run=20261204T100000Z"} {
		if w := b.do("GET", p, "", false); w.Code != http.StatusUnauthorized {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
}

func TestResultsAndMeasurement(t *testing.T) {
	b := signed(t)
	b.ok = true
	b.runs = []ooni.Run{{ID: "20261204T100000Z", Groups: []string{"websites"}, Outcome: ooni.RunOK}}
	b.ms = []ooni.Measurement{{Test: "web_connectivity", Input: "https://example.com/", Outcome: ooni.OutcomeAnomaly, Category: "dns"},
		{Test: "web_connectivity", Outcome: ooni.OutcomeOK}}
	w := b.do("GET", "/api/ooni/results", "", false)
	var r struct {
		Runs []struct {
			ID      string       `json:"id"`
			Summary ooni.Summary `json:"summary"`
		} `json:"runs"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil || len(r.Runs) != 1 || r.Runs[0].Summary.Anomalies != 1 || r.Runs[0].Summary.Categories["dns"] != 1 {
		t.Fatalf("%v %s", err, w.Body)
	}
	if w := b.do("GET", "/api/ooni/measurement?run=20261204T100000Z", "", false); w.Code != 200 || !strings.Contains(w.Body.String(), `"category":"dns"`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	for _, q := range []string{"../../etc", "20261204T100000", "x"} {
		if w := b.do("GET", "/api/ooni/measurement?run="+q, "", false); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", q, w.Code)
		}
	}
	if w := b.do("GET", "/api/ooni/measurement?run=20261205T100000Z", "", false); w.Code != http.StatusNotFound {
		t.Fatalf("%d", w.Code)
	}
	b.answer = oonisvc.Response{Program: "ready", Running: "20261204T110000Z"}
	if w := b.do("GET", "/api/ooni/status", "", false); !strings.Contains(w.Body.String(), `"running":"20261204T110000Z"`) ||
		!strings.Contains(w.Body.String(), `"next":"2026-12-06T03:30:00Z"`) {
		t.Fatalf("%s", w.Body)
	}
}
