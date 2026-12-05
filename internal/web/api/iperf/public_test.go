//go:build !router

package iperf_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	nmbclock "nmb/internal/clock"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nmb/internal/iperfpub"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/web/api/iperf"
	"nmb/internal/web/login"
	"nmb/internal/web/server"
	"nmb/internal/web/ui"
)

const password = "correct horse battery"

// pubBed is the web server with the public area over a picker whose connects are faked.
type pubBed struct {
	t            *testing.T
	clk          *fake.FakeClock
	srv          *server.Server
	pick         *iperfpub.Picker
	dialed       []string
	audits       []string
	cookie, csrf string
}

func newPubBed(t *testing.T) *pubBed {
	b := &pubBed{t: t, clk: fake.New(time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC), nil)}
	dir := t.TempDir()
	path := filepath.Join(dir, "web-login")
	own := login.Owner{UID: os.Getuid(), GID: os.Getgid()}
	random := func(p []byte) error { _, err := rand.Read(p); return err }
	h, err := login.NewHash([]byte(password), 10000, random)
	if err != nil || login.WriteFile(path, h.Format(), own) != nil {
		t.Fatal(err)
	}
	l, err := login.NewGeneral(login.GeneralConfig{Config: login.Config{Clock: b.clk, Path: path, Owner: own, Random: random},
		OwnPath: filepath.Join(dir, "own"), OwnOwner: own})
	if err != nil {
		t.Fatal(err)
	}
	l.SetIterations(10000)
	u, err := ui.Load()
	if err != nil {
		t.Fatal(err)
	}
	if b.srv, err = server.New(server.Config{Clock: b.clk, UI: u, Auth: l,
		Health: func() string { return server.HealthOK }, Getuid: func() int { return 1000 }}); err != nil {
		t.Fatal(err)
	}
	b.pick = &iperfpub.Picker{Path: filepath.Join(dir, "iperf-best"), List: []iperfpub.Server{
		{Host: "a.example", Port: 5201, Continent: "Europe", Site: "Paris"},
		{Host: "b.example", Port: 9200, Continent: "Asia", Site: "Tokyo"}},
		Prober: iperfpub.Prober{Clock: nmbclock.New(nil, nil), Connect: func(_ context.Context, addr string) (time.Duration, error) {
			b.dialed = append(b.dialed, addr)
			if addr == "b.example:9200" {
				return 5 * time.Millisecond, nil
			}
			return 0, errors.New("refused")
		}, Parallel: 1}}
	a, err := iperf.NewPublic(b.pick, func(e string, n []string) { b.audits = append(b.audits, e+":"+strings.Join(n, ",")) })
	if err != nil || a.Register(b.srv) != nil {
		t.Fatal(err)
	}
	return b
}

func (b *pubBed) signIn() {
	a := b.do("POST", "/api/auth/login", `{"username":"admin","password":"`+password+`"}`)
	var s struct {
		CSRF string `json:"csrf"`
	}
	if a.Code != 200 || json.Unmarshal(a.Body.Bytes(), &s) != nil {
		b.t.Fatalf("login: %d %s", a.Code, a.Body)
	}
	b.csrf = s.CSRF
	b.cookie, _, _ = strings.Cut(strings.TrimPrefix(a.Header().Get("Set-Cookie"), server.CookieName+"="), ";")
}

func (b *pubBed) do(method, target, body string) *httptest.ResponseRecorder {
	b.clk.Advance(11 * time.Second)
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	if method == "POST" {
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-NMB-CSRF", b.csrf)
	}
	r.RemoteAddr, r.Host = "127.0.0.1:40000", "localhost"
	if b.cookie != "" {
		r.Header.Set("Cookie", server.CookieName+"="+b.cookie)
	}
	local := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 80}
	r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, local))
	w := httptest.NewRecorder()
	b.srv.ServeHTTP(w, r)
	return w
}

// MISC-A7: the routes are owner only: without a session nothing is listed or dialled.
func TestPublicOwnerOnly(t *testing.T) {
	b := newPubBed(t)
	for _, c := range [][2]string{{"GET", "/api/iperf/servers"}, {"POST", "/api/iperf/probe"}, {"POST", "/api/iperf/best"}} {
		if w := b.do(c[0], c[1], `{}`); w.Code != http.StatusUnauthorized && w.Code != http.StatusForbidden {
			t.Errorf("%s %s: %d", c[0], c[1], w.Code)
		}
	}
	if len(b.dialed) != 0 || b.pick.On() {
		t.Fatal("acted without a session")
	}
}

// MISC-A7: the list filters by continent and search; an unknown continent is refused.
func TestPublicList(t *testing.T) {
	b := newPubBed(t)
	b.signIn()
	w := b.do("GET", "/api/iperf/servers?continent=asia&search=tok", "")
	var v struct {
		Count   int               `json:"count"`
		Servers []iperfpub.Server `json:"servers"`
		Source  map[string]string `json:"source"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil || v.Count != 1 || v.Servers[0].Host != "b.example" ||
		v.Source["sha256"] != iperfpub.SourceSHA256 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := b.do("GET", "/api/iperf/servers?continent=mars", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown continent: %d", w.Code)
	}
}

// MISC-A8: a probe reaches only listed servers (any other host or port is refused before a
// dial); a probe of the list names the lowest-latency server.
func TestPublicProbe(t *testing.T) {
	b := newPubBed(t)
	b.signIn()
	for _, body := range []string{`{"host":"192.168.1.1","port":22}`, `{"host":"a.example","port":22}`, `{"host":"evil.example"}`} {
		if w := b.do("POST", "/api/iperf/probe", body); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "not_listed") {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	if len(b.dialed) != 0 {
		t.Fatalf("dialled %v", b.dialed)
	}
	w := b.do("POST", "/api/iperf/probe", `{}`)
	var v struct {
		Best    iperfpub.Result   `json:"best"`
		Results []iperfpub.Result `json:"results"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil || v.Best.Host != "b.example" || len(v.Results) != 2 ||
		v.Results[0].RTTMs != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := b.do("POST", "/api/iperf/probe", `{"host":"A.example","port":5201}`); w.Code != 200 || b.dialed[len(b.dialed)-1] != "a.example:5201" {
		t.Fatalf("one server: %d %v", w.Code, b.dialed)
	}
}

// MISC-A9: the best-server switch is saved and audited; a body without "on" is refused.
func TestPublicBestSwitch(t *testing.T) {
	b := newPubBed(t)
	b.signIn()
	if w := b.do("POST", "/api/iperf/best", `{}`); w.Code != http.StatusBadRequest || b.pick.On() {
		t.Fatalf("no member: %d", w.Code)
	}
	if w := b.do("POST", "/api/iperf/best", `{"on":true}`); w.Code != 200 || !b.pick.On() ||
		len(b.audits) != 1 || b.audits[0] != "web_iperf3_best_server:iperf.public.best,on" {
		t.Fatalf("%d %v", w.Code, b.audits)
	}
}

func TestNewPublicNeedsList(t *testing.T) {
	if _, err := iperf.NewPublic(&iperfpub.Picker{}, nil); err == nil {
		t.Fatal("an area without a list")
	}
}
