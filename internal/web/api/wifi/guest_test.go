//go:build !router

package wifi_test

import (
	"context"
	"strings"
	"testing"
	"time"

	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/websrv"
	area "nmb/internal/web/api/wifi"
)

func guestBed(t *testing.T) *bed {
	b := &bed{t: t, clk: fake.New(time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC), nil)}
	b.srv = websrv.General(t, b.clk, password, hashRounds)
	a, err := area.New(func(context.Context) (any, error) { return map[string]string{"state": "ok"}, nil }, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.WithGuest(area.Client{}); err == nil {
		t.Fatal("a guest receiver without its parts")
	}
	err = a.WithGuest(area.Client{
		Call: func(_ context.Context, r area.ClientRequest) (any, error) {
			b.calls = append(b.calls, r)
			return map[string]any{"station": map[string]string{"state": "connected"}}, nil
		},
		Audit: func(e string, n []string) { b.audits = append(b.audits, e+":"+strings.Join(n, ",")) }})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Register(b.srv); err != nil {
		t.Fatal(err)
	}
	return b
}

// The guest routes reach netd's guest verbs, owner only; changes are audited by route name, a
// read is not, and the passphrase goes to the call but never to the audit.
func TestGuestRoutes(t *testing.T) {
	b := guestBed(t)
	if w := b.do("GET", "/api/wifi/guest", "", false); w.Code == 200 || len(b.calls) != 0 {
		t.Fatalf("signed out: %d", w.Code)
	}
	b.signIn()
	for _, r := range []struct{ method, path, body, op string }{
		{"GET", "/api/wifi/guest", "", "guest.status"},
		{"GET", "/api/wifi/guest/saved", "", "guest.saved"},
		{"POST", "/api/wifi/guest/scan", `{}`, "guest.scan"},
		{"POST", "/api/wifi/guest/connect", `{}`, "guest.connect"},
		{"POST", "/api/wifi/guest/disconnect", `{}`, "guest.disconnect"},
		{"POST", "/api/wifi/guest/probe", `{}`, "guest.probe"},
		{"POST", "/api/wifi/guest/on", `{}`, "guest.on"},
		{"POST", "/api/wifi/guest/off", `{}`, "guest.off"},
		{"POST", "/api/wifi/guest/saved/activate", `{"ssid":"Guest"}`, "guest.saved.activate"},
		{"POST", "/api/wifi/guest/saved/delete", `{"ssid":"Guest"}`, "guest.saved.delete"},
		{"POST", "/api/wifi/guest/join", `{"ssid":"Guest","passphrase":"guest pass 1","save":true}`, "guest.join"},
	} {
		if w := b.do(r.method, r.path, r.body, true); w.Code != 200 || b.calls[len(b.calls)-1].Op != r.op {
			t.Fatalf("%s: %d %s", r.path, w.Code, w.Body)
		}
	}
	last := b.calls[len(b.calls)-1]
	if last.SSID != "Guest" || last.Pass != "guest pass 1" || !last.Save {
		t.Fatalf("join call %+v", last)
	}
	if len(b.audits) != 9 || b.audits[8] != "web_wifi_guest:wifi.guest.join" || strings.Contains(strings.Join(b.audits, " "), "guest pass") {
		t.Fatalf("audits %v", b.audits)
	}
	if w := b.do("POST", "/api/wifi/guest/join", `{"ssid":"`+strings.Repeat("x", 33)+`"}`, true); w.Code == 200 {
		t.Fatal("a 33-byte name taken")
	}
	if w := b.do("POST", "/api/wifi/guest/probe", `{}`, false); w.Code == 200 {
		t.Fatal("no CSRF taken")
	}
}
