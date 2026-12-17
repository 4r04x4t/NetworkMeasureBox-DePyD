//go:build !router

package datacap_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
	"nmb/internal/speedstore"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/websrv"
	area "nmb/internal/web/api/datacap"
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
	usage  speedstore.Usage
	trust  speedstore.UsageTrust
	dc     speedconf.DataCap
	daily  float64
	cookie string
	csrf   string
}

func newBed(t *testing.T, at time.Time) *bed {
	b := &bed{
		t:   t,
		clk: fake.New(at, nil),
		trust: speedstore.UsageTrust{
			DayKnown: true, PeriodKnown: true,
		},
	}
	b.srv = websrv.General(t, b.clk, password, hashRounds)
	a, err := area.New(area.Deps{
		Usage:  func() (speedstore.Usage, speedstore.UsageTrust) { return b.usage, b.trust },
		Config: func() (speedconf.DataCap, float64) { return b.dc, b.daily },
		Clock:  b.clk,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Register(b.srv); err != nil {
		t.Fatal(err)
	}
	return b
}

func (b *bed) do(method, target, body string) *httptest.ResponseRecorder {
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

func (b *bed) signIn() {
	a := b.do("POST", "/api/auth/login", `{"username":"admin","password":"`+password+`"}`)
	if a.Code != 200 {
		b.t.Fatalf("login: %d %s", a.Code, a.Body)
	}
	b.cookie, _, _ = strings.Cut(strings.TrimPrefix(a.Header().Get("Set-Cookie"), server.CookieName+"="), ";")
}

func TestDataCapDailyAndMonthlyReset(t *testing.T) {
	b := newBed(t, time.Date(2026, 12, 16, 14, 0, 0, 0, time.UTC))
	if w := b.do("GET", "/api/data-cap", ""); w.Code != 401 {
		t.Fatalf("unauthenticated status %d", w.Code)
	}
	b.signIn()
	b.usage = speedstore.Usage{
		DayStartTS:    time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC).UnixMilli(),
		DayBytes:      3_500_000,
		Period:        "month",
		PeriodStartTS: time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC).UnixMilli(),
		PeriodBytes:   12_000_000,
		Links: []speedstore.LinkUsage{
			{Link: "eth0", DayBytes: 2_500_000, PeriodBytes: 9_000_000},
			{Link: "wlan0", DayBytes: 1_000_000, PeriodBytes: 3_000_000},
		},
	}
	b.dc = speedconf.DataCap{
		Period: schema.DataCapPeriodMonth, ResetDay: 10,
		WiredMB: schema.OptInt{Value: 5000, Set: true}, DecisionWired: "cap",
	}
	b.daily = 5

	w := b.do("GET", "/api/data-cap", "")
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var got area.View
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	wantDayReset := time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC).UnixMilli()
	wantPeriodReset := time.Date(2027, 1, 10, 0, 0, 0, 0, time.UTC).UnixMilli()
	if got.DayNextResetTS != wantDayReset || got.PeriodNextResetTS != wantPeriodReset {
		t.Fatalf("resets got (%d, %d), want (%d, %d)", got.DayNextResetTS, got.PeriodNextResetTS, wantDayReset, wantPeriodReset)
	}
	if got.DayRemainingBytes == nil || *got.DayRemainingBytes != 1_500_000 || len(got.Links) != 2 {
		t.Fatalf("got %+v", got)
	}
}
