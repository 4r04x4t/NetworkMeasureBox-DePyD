//go:build !router

package liveqos_test

import (
	"context"
	"encoding/json"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nmb/internal/landev"
	"nmb/internal/netx"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/websrv"
	area "nmb/internal/web/api/liveqos"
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
	link   string
	cnt    netx.Counters
	wan    uint64
	hasWAN bool
	devs   []landev.Device
	cookie string
}

func newBed(t *testing.T) *bed {
	b := &bed{
		t:    t,
		clk:  fake.New(time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC), nil),
		link: "eth0",
	}
	b.srv = websrv.General(t, b.clk, password, hashRounds)
	a, err := area.New(area.Deps{
		Clock:         b.clk,
		MeasuringLink: func(context.Context) string { return b.link },
		Counters:      func(string) (netx.Counters, error) { return b.cnt, nil },
		WANBytes:      func(context.Context) (uint64, bool) { return b.wan, b.hasWAN },
		Clients: func(context.Context) (landev.List, error) {
			return landev.List{State: landev.StateOK, Devices: b.devs}, nil
		},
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
	b.clk.Advance(2 * time.Second)
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	if method == "POST" {
		r.Header.Set("Content-Type", "application/json")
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

func TestLiveQoSRatesResetAndClients(t *testing.T) {
	b := newBed(t)
	if w := b.do("GET", "/api/network/live-qos", ""); w.Code != 401 {
		t.Fatalf("unauthenticated status %d", w.Code)
	}
	b.signIn()
	b.cnt = netx.Counters{RxBytes: 1_000_000, TxBytes: 500_000}
	b.wan, b.hasWAN = 2_000_000, true
	b.devs = []landev.Device{
		{IP: reserved.IPv4(reserved.BlockBoxWAN, 10).String(), Name: "laptop", Link: "br0", State: "reachable"},
		{IP: reserved.IPv4(reserved.BlockBoxWAN, 11).String(), Name: "printer", Link: "br0", State: "stale"},
	}

	// First poll seeds baselines; rates stay nil.
	w1 := b.do("GET", "/api/network/live-qos", "")
	var v1 area.View
	if w1.Code != 200 || json.Unmarshal(w1.Body.Bytes(), &v1) != nil {
		t.Fatalf("first poll: %d %s", w1.Code, w1.Body)
	}
	if v1.RxBps != nil || v1.GatewayWANBps != nil || v1.ActiveClients != 1 || v1.KnownClients != 2 {
		t.Fatalf("v1 unexpected: %+v", v1)
	}

	// Advance clock by 2s inside do(), adding 125_000 rx bytes (500 kbps) and 25_000 tx bytes (100 kbps).
	b.cnt = netx.Counters{RxBytes: 1_125_000, TxBytes: 525_000}
	b.wan = 2_250_000
	w2 := b.do("GET", "/api/network/live-qos", "")
	var v2 area.View
	if w2.Code != 200 || json.Unmarshal(w2.Body.Bytes(), &v2) != nil {
		t.Fatalf("second poll: %d %s", w2.Code, w2.Body)
	}
	if v2.RxBps == nil || math.Abs(*v2.RxBps-500_000) > 100 || math.Abs(*v2.TxBps-100_000) > 100 {
		t.Fatalf("rates got rx=%v tx=%v", v2.RxBps, v2.TxBps)
	}
	if v2.GatewayWANBps == nil || math.Abs(*v2.GatewayWANBps-1_000_000) > 100 {
		t.Fatalf("gateway wan rate got %v", v2.GatewayWANBps)
	}

	// Counter wrap or link switch resets deltas safely (no negative/underflow rates).
	b.link = "wlan0"
	b.cnt = netx.Counters{RxBytes: 100, TxBytes: 50}
	w3 := b.do("GET", "/api/network/live-qos", "")
	var v3 area.View
	if w3.Code != 200 || json.Unmarshal(w3.Body.Bytes(), &v3) != nil || v3.RxBps != nil {
		t.Fatalf("link change should reset rate, got %+v", v3)
	}
}
