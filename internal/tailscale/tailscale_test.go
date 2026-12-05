//go:build !router

package tailscale

import (
	"context"
	"errors"
	nmbclock "nmb/internal/clock"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)

func TestReadRunning(t *testing.T) {
	f := newFake(t, statusRunning, prefsPlain)
	st, err := New(f.path, nmbclock.New(nil, nil)).Read(context.Background(), now, true)
	if err != nil {
		t.Fatal(err)
	}
	if st.State != StateRunning || st.Online == nil || !*st.Online {
		t.Fatalf("state %q online %v", st.State, st.Online)
	}
	checkRunningValues(t, st)
	if st.Prefs == nil || st.Prefs.AdvertiseRoutes[0] != "192.168.8.0/24" || st.Prefs.AdvertiseExitNode {
		t.Fatalf("prefs %+v", st.Prefs)
	}
	if st.LoginURL != nil || st.MeasuringVia || st.Unexpected {
		t.Fatalf("login %v via %v unexpected %v", st.LoginURL, st.MeasuringVia, st.Unexpected)
	}
	for i, h := range f.headers {
		if h.Get("Sec-Tailscale") != "localapi" || f.hosts[i] != localHost {
			t.Fatalf("request %d: host %q header %q", i, f.hosts[i], h.Get("Sec-Tailscale"))
		}
	}
}

// checkRunningValues compares the running status with the fake's values.
func checkRunningValues(t *testing.T, st Status) {
	t.Helper()
	if *st.IPv4 != "100.101.102.103" || *st.IPv6 != "fd7a:115c:a1e0::1" || *st.DNSName != "nmb.tail1234.ts.net" {
		t.Fatalf("addresses %v %v %v", *st.IPv4, *st.IPv6, *st.DNSName)
	}
	if *st.PeersCount != 2 || *st.PeersOnline != 1 || len(st.Peers) != 2 {
		t.Fatalf("peers %d/%d %d", *st.PeersCount, *st.PeersOnline, len(st.Peers))
	}
	if len(st.ExitOptions) != 1 || st.ExitOptions[0].ID != "nEXIT1CNTRL" || *st.ExitOptions[0].Name != "exit?b?" {
		t.Fatalf("exit options %+v (markup must be replaced)", st.ExitOptions)
	}
}

// TestNotRunning: no socket is the state not_running, never values (N15-R7).
func TestNotRunning(t *testing.T) {
	_, err := New(filepath.Join(t.TempDir(), "none"), nmbclock.New(nil, nil)).Read(context.Background(), now, false)
	if !errors.Is(err, ErrNotRunning) {
		t.Fatalf("err %v, want ErrNotRunning", err)
	}
}

func TestStates(t *testing.T) {
	cases := []struct {
		backend, want string
		online        *bool
	}{
		{"NeedsLogin", StateNeedsLogin, nil}, {"Stopped", StateStopped, nil},
		{"NeedsMachineAuth", StateNeedsApprove, ptr(false)}, {"Starting", StateStarting, ptr(false)},
		{"Weird", StateUnknown, ptr(false)}, {"InUseOtherUser", StateOtherUser, ptr(false)},
	}
	for _, c := range cases {
		st, err := Parse([]byte(`{"BackendState":"`+c.backend+`"}`), nil, now, true)
		if err != nil || st.State != c.want || !samePtr(st.Online, c.online) {
			t.Fatalf("%s: %q %v %v", c.backend, st.State, st.Online, err)
		}
		if st.PeersCount != nil || st.IPv4 != nil || st.Version != nil {
			t.Fatalf("%s: unknown values must be null: %+v", c.backend, st)
		}
	}
	st, _ := Parse([]byte(`{"BackendState":"Running","Self":{"Online":true,"KeyExpiry":"2026-01-01T00:00:00Z"}}`), nil, now, false)
	if st.State != StateKeyExpired || *st.Online {
		t.Fatalf("expired key: %q %v", st.State, *st.Online)
	}
}

// TestLoginLink (N15-R9): shown only with withLink, only from Tailscale's hosts.
func TestLoginLink(t *testing.T) {
	good := `{"BackendState":"NeedsLogin","AuthURL":"https://login.tailscale.com/a/0123abcd"}`
	st, _ := Parse([]byte(good), nil, now, true)
	if st.LoginURL == nil || *st.LoginURL != "https://login.tailscale.com/a/0123abcd" {
		t.Fatalf("link not shown: %v", st.LoginURL)
	}
	st, _ = Parse([]byte(good), nil, now, false)
	if st.LoginURL != nil {
		t.Fatal("link shown without withLink")
	}
	for _, bad := range []string{"http://login.tailscale.com/a/1", "https://evil.example/a/1",
		"https://user@login.tailscale.com/a/1", "https://login.tailscale.com:8443/a/1",
		"https://login.tailscale.com.evil.example/a", "https://login.tailscale.com/a/1 x", "javascript:alert(1)",
		"https://login.tailscale.com/" + strings.Repeat("a", 2100)} {
		if _, ok := CheckLoginURL(bad); ok {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func TestParseRoutes(t *testing.T) {
	if p, err := ParseRoutes([]string{"192.168.8.0/24", "fd00:1::/64"}); err != nil || len(p) != 2 {
		t.Fatalf("%v %v", p, err)
	}
	for _, bad := range [][]string{{"192.168.8.1/24"}, {"0.0.0.0/0"}, {"::/0"}, {"127.0.0.0/8"}, {"224.0.0.0/4"},
		{"fe80::/64"}, {"10.0.0.0/8", "10.0.0.0/8"}, {"x"}, make([]string, MaxRoutes+1)} {
		if _, err := ParseRoutes(bad); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
}

func TestApplyExitNodeAndRoutes(t *testing.T) {
	f := newFake(t, statusRunning, prefsPlain)
	c := New(f.path, nmbclock.New(nil, nil))
	id := "nEXIT1CNTRL"
	if err := c.Apply(context.Background(), Change{ExitNode: &id}, now); err != nil {
		t.Fatal(err)
	}
	m := f.lastPatch()
	if m["ExitNodeID"] != id || m["ExitNodeIDSet"] != true || len(m) != 2 {
		t.Fatalf("patch %v", m)
	}
	other := "nPHONE1CNTRL"
	if err := c.Apply(context.Background(), Change{ExitNode: &other}, now); !errors.Is(err, ErrBadExitNode) {
		t.Fatalf("a peer that offers no exit node: %v", err)
	}
	on := true
	if err := c.Apply(context.Background(), Change{AdvertiseExitNode: &on}, now); err != nil {
		t.Fatal(err)
	}
	m = f.lastPatch()
	routes, _ := m["AdvertiseRoutes"].([]any)
	if m["AdvertiseRoutesSet"] != true || len(routes) != 3 || routes[0] != "192.168.8.0/24" || routes[1] != "0.0.0.0/0" {
		t.Fatalf("exit node advertised: kept routes expected: %v", m)
	}
	checkSetRoutes(t, f, c)
}

// checkSetRoutes: a route change sends only the route masks.
func checkSetRoutes(t *testing.T, f *fakeAPI, c *Client) {
	t.Helper()
	on := true
	r, _ := ParseRoutes([]string{"10.1.0.0/16"})
	if err := c.Apply(context.Background(), Change{SetRoutes: true, AdvertiseRoutes: r, AcceptRoutes: &on}, now); err != nil {
		t.Fatal(err)
	}
	m := f.lastPatch()
	if routes, _ := m["AdvertiseRoutes"].([]any); len(routes) != 1 || m["RouteAll"] != true || m["RouteAllSet"] != true {
		t.Fatalf("patch %v", m)
	}
	for k := range m {
		switch k {
		case "AdvertiseRoutes", "AdvertiseRoutesSet", "RouteAll", "RouteAllSet":
		default:
			t.Fatalf("a mask outside the fixed set was sent: %s", k)
		}
	}
}

func TestRunningAndLogin(t *testing.T) {
	f := newFake(t, `{"BackendState":"NeedsLogin"}`, prefsPlain)
	c := New(f.path, nmbclock.New(nil, nil))
	if err := c.SetRunning(context.Background(), true, now); err != nil {
		t.Fatal(err)
	}
	if m := f.lastPatch(); m["WantRunning"] != true || m["WantRunningSet"] != true {
		t.Fatalf("patch %v", m)
	}
	if len(f.posts) != 1 || f.posts[0] != "/localapi/v0/login-interactive" {
		t.Fatalf("posts %v", f.posts)
	}
	if err := c.SetRunning(context.Background(), false, now); err != nil {
		t.Fatal(err)
	}
	if m := f.lastPatch(); m["WantRunning"] != nil || m["WantRunningSet"] != true {
		t.Fatalf("down patch %v", m)
	}
	if err := c.Logout(context.Background()); err != nil || f.posts[1] != "/localapi/v0/logout" {
		t.Fatalf("logout %v %v", err, f.posts)
	}
}

// TestReadOnly: without the operator setting tailscaled refuses writes; the error says so.
func TestReadOnly(t *testing.T) {
	f := newFake(t, statusRunning, prefsPlain)
	f.readOnly = true
	if err := New(f.path, nmbclock.New(nil, nil)).SetRunning(context.Background(), false, now); !errors.Is(err, ErrForbidden) {
		t.Fatalf("err %v", err)
	}
}

// TestBoundedRead: an answer over the bound is refused, not read whole.
func TestBoundedRead(t *testing.T) {
	f := newFake(t, `{"Version":"`+strings.Repeat("x", maxStatus)+`"}`, prefsPlain)
	if _, err := New(f.path, nmbclock.New(nil, nil)).RawStatus(context.Background()); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err %v", err)
	}
}

func TestPrefsExitAdvertised(t *testing.T) {
	p, err := ParsePrefs([]byte(`{"AdvertiseRoutes":["0.0.0.0/0","::/0","10.0.0.0/8"],"ExitNodeID":"nX1"}`))
	if err != nil || !p.AdvertiseExitNode || len(p.AdvertiseRoutes) != 1 || *p.ExitNodeID != "nX1" {
		t.Fatalf("%+v %v", p, err)
	}
	st, _ := Parse([]byte(statusRunning), []byte(`{"ExitNodeID":"nX1"}`), now, false)
	if !st.MeasuringVia {
		t.Fatal("an exit node in use must be shown as carrying the measurements")
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte(statusRunning), []byte(prefsPlain))
	f.Add([]byte(`{"BackendState":"NeedsLogin","AuthURL":"https://login.tailscale.com/a/1"}`), []byte(`{}`))
	f.Fuzz(func(t *testing.T, s, p []byte) {
		st, err := Parse(s, p, now, true)
		if err != nil {
			return
		}
		if st.LoginURL != nil {
			if _, ok := CheckLoginURL(*st.LoginURL); !ok {
				t.Fatal("unchecked link shown")
			}
		}
		for _, v := range []*string{st.DNSName, st.HostName, st.Version} {
			if v != nil && strings.ContainsAny(*v, "<>\x1b\n") {
				t.Fatalf("unsafe text %q", *v)
			}
		}
		if len(st.Peers) > MaxPeersShown {
			t.Fatal("too many peers shown")
		}
	})
}

func FuzzParseRoutes(f *testing.F) {
	f.Add("192.168.0.0/16")
	f.Fuzz(func(t *testing.T, s string) {
		out, err := ParseRoutes([]string{s})
		if err == nil && (out[0].Bits() == 0 || out[0] != out[0].Masked() || out[0].Addr().IsLoopback()) {
			t.Fatalf("accepted %v", out[0])
		}
	})
}

func ptr[T any](v T) *T { return &v }

func samePtr(a, b *bool) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }
