//go:build !router

package netdsvc

import (
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"nmb/internal/clock"
	"nmb/internal/netd/portal"
	"nmb/internal/netd/portalstate"
)

// fakePortal is a hotel portal: the check is redirected until the room is sent.
type fakePortal struct {
	mu     sync.Mutex
	passed bool
	posts  []string
}

const hotel = `<html><title>Hotel</title><p>Terms: be nice.</p><form method="post" action="/login">
<input type="hidden" name="tok" value="z"><input name="room"><input type="checkbox" name="ok"></form></html>`

func (f *fakePortal) Do(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	resp := &http.Response{StatusCode: 200, Header: http.Header{}, Request: r, Body: io.NopCloser(strings.NewReader(""))}
	switch {
	case r.URL.String() == portal.CheckURL && f.passed:
		resp.StatusCode = 204
	case r.URL.String() == portal.CheckURL:
		resp.StatusCode = 302
		resp.Header.Set("Location", "http://hotel.example/start")
	case r.Method == http.MethodPost:
		b, _ := io.ReadAll(r.Body)
		f.posts = append(f.posts, string(b))
		f.passed = strings.Contains(string(b), "room=12")
	default:
		resp.Body = io.NopCloser(strings.NewReader(hotel))
	}
	return resp, nil
}

func testPortal(t *testing.T) (*portalCtl, *fakePortal, string) {
	t.Helper()
	d := t.TempDir()
	f := &fakePortal{}
	var logs []string
	p := &portalCtl{clk: clock.New(nil, nil), logf: func(s string) { logs = append(logs, s) },
		vault:     portal.Vault{KeyFile: filepath.Join(d, "key"), File: filepath.Join(d, "logins")},
		trialFile: filepath.Join(d, "trial"), pubFile: filepath.Join(d, "portal.json"), autoAt: map[string]clock.Mono{},
		client: func(portalLink, http.CookieJar) portal.Doer { return f }}
	p.jar, _ = cookiejar.New(nil)
	return p, f, d
}

func TestPortalFlow(t *testing.T) {
	ctx := context.Background()
	p, f, d := testPortal(t)
	p.follow(ctx, portalLink{Name: "wlan1", Network: "Hotel", Uplink: true})
	if r := p.call(ctx, PortalRequest{Op: OpPortalStatus}); r.Check == nil || r.Check.State != portal.StatePortal || r.Offered {
		t.Fatalf("status: %+v", r)
	}
	if !portalstate.HeldUplink(p.pubFile) {
		t.Fatal("the held uplink must be published")
	}
	if r := p.call(ctx, PortalRequest{Op: OpPortalPage}); r.Error != ErrPortalNotOffered {
		t.Fatalf("the relay must not be offered without the trial: %+v", r.Error)
	}
	if err := os.WriteFile(filepath.Join(d, "trial"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r := p.call(ctx, PortalRequest{Op: OpPortalPage})
	if r.Error != "" || r.Page == nil || len(r.Page.Forms) != 1 || !strings.Contains(string(r.HTML), "be nice") {
		t.Fatalf("page: %+v", r)
	}
	if len(f.posts) != 0 {
		t.Fatal("nothing is sent before the user sends it")
	}
	r = p.call(ctx, PortalRequest{Op: OpPortalSubmit, Values: map[string]string{"room": "12", "ok": "on"}, Save: true})
	if r.Error != "" || len(f.posts) != 1 || !strings.Contains(f.posts[0], "tok=z") {
		t.Fatalf("submit: %+v %v", r.Error, f.posts)
	}
	p.check(ctx)
	if r := p.call(ctx, PortalRequest{Op: OpPortalStatus}); r.Check.State != portal.StateOpen || !r.Saved || r.Auto {
		t.Fatalf("after: %+v", r)
	}
	if b, _ := os.ReadFile(filepath.Join(d, "logins")); strings.Contains(string(b), "12") {
		t.Fatal("the login must be sealed")
	}
	portalAutoLogin(t, p, f)
}

// portalAutoLogin: a saved login goes in by itself only with auto on, and is logged.
func portalAutoLogin(t *testing.T, p *portalCtl, f *fakePortal) {
	ctx := context.Background()
	// the session ends: with auto off, nothing is sent
	f.passed = false
	p.check(ctx)
	if len(f.posts) != 1 {
		t.Fatal("auto off: no login")
	}
	if r := p.call(ctx, PortalRequest{Op: OpPortalAuto, On: true}); r.Error != "" || !r.Auto {
		t.Fatalf("auto: %+v", r)
	}
	f.passed = true
	p.check(ctx)
	f.passed = false
	p.check(ctx) // expired again: the saved login goes in by itself
	if len(f.posts) != 2 || !strings.Contains(f.posts[1], "room=12") {
		t.Fatalf("auto login: %v", f.posts)
	}
	last := p.call(ctx, PortalRequest{Op: OpPortalStatus}).Events
	if e := last[len(last)-1]; e.What != "auto_login" || !e.OK || e.Fingerprint == "" {
		t.Fatalf("the automatic login must be logged: %+v", e)
	}
	if r := p.call(ctx, PortalRequest{Op: OpPortalForget}); r.Error != "" || r.Saved {
		t.Fatalf("forget: %+v", r)
	}
}
