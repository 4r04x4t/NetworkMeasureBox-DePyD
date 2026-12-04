//go:build !router

package dyndns

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	fake "nmb/internal/testbed/clock"
)

const duckToken = "0123abcd-4567-89ab-cdef-0123456789ab"

func duck() Settings {
	return Settings{Enabled: true, Provider: ProviderDuckDNS, Domain: "mybox", Token: duckToken, IntervalMin: 10}
}

func TestValid(t *testing.T) {
	for _, c := range []struct {
		p, d, tok string
		ok        bool
	}{
		{ProviderDuckDNS, "mybox", duckToken, true},
		{ProviderDuckDNS, "mybox.duckdns.org", duckToken, true},
		{ProviderDuckDNS, "my.box", duckToken, false},
		{ProviderDuckDNS, "mybox", "x" + duckToken[1:], false},
		{ProviderDuckDNS, "mybox", "", false},
		{ProviderDuckDNS, "-a", duckToken, false},
		{ProviderDynv6, "home.dynv6.net", "abc_DEF-1", true},
		{ProviderDynv6, "home", "abc", false},
		{ProviderDynv6, "home.dynv6.net", "a b", false},
		{ProviderDynv6, "home.dynv6.net", "a&token=x", false},
		{"other", "home.dynv6.net", "abc", false},
	} {
		s := Settings{Provider: c.p, Domain: c.d, Token: c.tok}
		if s.Ready() != c.ok {
			t.Errorf("%+v: %v", c, !c.ok)
		}
	}
}

func TestRequestURL(t *testing.T) {
	s := duck()
	s.Domain, s.CustomIP, s.CustomIPv6, s.IPv6Mode = "mybox.duckdns.org", "203.0.113.5", "2001:db8::1", "auto"
	u, ok := RequestURL(s)
	p, err := url.Parse(u)
	if !ok || err != nil || p.Scheme != "https" || p.Host != "www.duckdns.org" {
		t.Fatalf("%s %v", u, err)
	}
	q := p.Query()
	if q.Get("domains") != "mybox" || q.Get("token") != duckToken || q.Get("ip") != "203.0.113.5" || q.Has("ipv6") {
		t.Fatalf("%v", q)
	}
	s.IPv6Mode = "custom"
	u, _ = RequestURL(s)
	if p, _ = url.Parse(u); p.Query().Get("ipv6") != "2001:db8::1" {
		t.Fatalf("%s", u)
	}
	s = Settings{Provider: ProviderDynv6, Domain: "home.dynv6.net", Token: "tok"}
	u, _ = RequestURL(s)
	if p, _ = url.Parse(u); p.Host != "dynv6.com" || p.Query().Get("zone") != "home.dynv6.net" || p.Query().Get("ipv4") != "auto" {
		t.Fatalf("%s", u)
	}
	if _, ok := RequestURL(Settings{Provider: ProviderDuckDNS}); ok {
		t.Fatal("an address without settings")
	}
}

func TestParseAnswer(t *testing.T) {
	for _, c := range []struct {
		p       string
		code    int
		body    string
		res, ip string
	}{
		{ProviderDuckDNS, 200, "OK\n198.51.100.7\n\nUPDATED", ResultOK, "198.51.100.7"},
		{ProviderDuckDNS, 200, "OK\n198.51.100.7\n\nNOCHANGE", ResultNoChange, "198.51.100.7"},
		{ProviderDuckDNS, 200, "OK", ResultOK, ""},
		{ProviderDuckDNS, 200, "KO", ResultRefused, ""},
		{ProviderDuckDNS, 200, "<html>", ResultBadAnswer, ""},
		{ProviderDuckDNS, 200, "OK\n<script>\n", ResultOK, ""},
		{ProviderDuckDNS, 302, "OK", ResultBadAnswer, ""},
		{ProviderDynv6, 200, "addresses updated", ResultOK, ""},
		{ProviderDynv6, 200, "addresses unchanged", ResultNoChange, ""},
		{ProviderDynv6, 401, "invalid authentication token", ResultRefused, ""},
		{ProviderDynv6, 500, "", ResultBadAnswer, ""},
	} {
		res, ip := ParseAnswer(c.p, c.code, []byte(c.body))
		if res != c.res || ip != c.ip {
			t.Errorf("%+v: %s %s", c, res, ip)
		}
	}
}

func FuzzParseAnswer(f *testing.F) {
	f.Add("OK\n1.2.3.4\n\nUPDATED", 200, true)
	f.Add("addresses updated", 200, false)
	f.Fuzz(func(t *testing.T, body string, code int, duckdns bool) {
		p := map[bool]string{true: ProviderDuckDNS, false: ProviderDynv6}[duckdns]
		res, ip := ParseAnswer(p, code, []byte(body))
		if res == "" || strings.ContainsAny(ip, "\n<>") {
			t.Fatalf("%q %q", res, ip)
		}
	})
}

type getter struct {
	mu    sync.Mutex
	links []string
	code  int
	body  string
	err   error
}

func (g *getter) get(_ context.Context, link string) (int, []byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.links = append(g.links, link)
	return g.code, []byte(g.body), g.err
}

func (g *getter) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.links)
}

// Off and unconfigured send nothing; a refusal counts; the status never holds the token; a
// transport error is "unreachable".
func TestUpdaterOnce(t *testing.T) {
	clk := fake.New(time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC), nil)
	g := &getter{code: 200, body: "KO"}
	s := duck()
	u, err := New(Deps{Clock: clk, Settings: func() Settings { return s }, Get: g.get})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	s.Enabled = false
	if u.step(ctx); u.Status().Result != ResultOff || g.count() != 0 {
		t.Fatalf("off: %+v", u.Status())
	}
	s.Enabled, s.Token = true, ""
	if u.step(ctx); u.Status().Result != ResultNotConfigured || g.count() != 0 {
		t.Fatalf("unconfigured: %+v", u.Status())
	}
	s.Token = duckToken
	u.step(ctx)
	u.step(ctx)
	if st := u.Status(); st.Result != ResultRefused || st.Fails != 2 || st.LastTS != clk.Wall().Unix() || st.FQDN != "mybox.duckdns.org" {
		t.Fatalf("refused: %+v", st)
	}
	g.body = "OK\n198.51.100.7\n\nUPDATED"
	if st := u.Once(ctx, s); st.Result != ResultOK || st.Fails != 0 || st.IP != "198.51.100.7" {
		t.Fatalf("ok: %+v", st)
	}
	g.err = errors.New("dial https://www.duckdns.org/update?token=" + duckToken)
	if st := u.Once(ctx, s); st.Result != ResultUnreachable || strings.Contains(statusText(st), duckToken) {
		t.Fatalf("unreachable: %+v", st)
	}
}

func statusText(s Status) string { return s.Result + s.IP + s.FQDN }

// The loop sends at start, then at each interval on the monotonic clock, and at once when woken.
func TestUpdaterRun(t *testing.T) {
	clk := fake.New(time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC), nil)
	g := &getter{code: 200, body: "OK"}
	s := duck()
	u, _ := New(Deps{Clock: clk, Settings: func() Settings { return s }, Get: g.get})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { u.Run(ctx); close(done) }()
	waitFor(t, func() bool { return g.count() == 1 })
	if err := clk.BlockUntilPending(1, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	clk.Advance(9 * time.Minute)
	if g.count() != 1 {
		t.Fatal("sent before the interval")
	}
	clk.Advance(time.Minute)
	waitFor(t, func() bool { return g.count() == 2 })
	u.Wake()
	waitFor(t, func() bool { return g.count() == 3 })
	cancel()
	<-done
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for i := 0; i < 2000 && !ok(); i++ {
		time.Sleep(time.Millisecond)
	}
	if !ok() {
		t.Fatal("condition not reached")
	}
}

// Values and Apply round-trip; a bad value leaves the setting as it was.
func TestApplyValues(t *testing.T) {
	s := duck()
	s.CustomIP, s.CustomIPv6, s.IPv6Mode = "203.0.113.5", "2001:db8::1", "custom"
	if got := Apply(Defaults(), s.Values()); got != s {
		t.Fatalf("%+v", got)
	}
	bad := map[string]string{"provider": "x", "domain": "A B", "token": "a&b", "update_interval_min": "0",
		"custom_ip": "::1", "custom_ipv6": "1.2.3.4", "ipv6_mode": "x", "enabled": "yes"}
	if got := Apply(s, bad); got != s {
		t.Fatalf("%+v", got)
	}
}
