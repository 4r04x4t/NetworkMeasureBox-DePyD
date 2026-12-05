//go:build !router

package netmode_test

import (
	"strings"
	"testing"

	area "nmb/internal/web/api/netmode"
	"nmb/internal/web/server"
)

// NETGAPS 3: the DNS test is the owner's with CSRF; fallback and restore need the password and
// go as timed changes of the DNS keys; no fallback server is a refusal before any change.
func TestDNSRoutes(t *testing.T) {
	b := newBed(t)
	if w := b.do("POST", "/api/network/dns/test", `{}`, false); w.Code != 401 && w.Code != 403 {
		t.Fatalf("anonymous: %d", w.Code)
	}
	b.signIn()
	if w := b.do("POST", "/api/network/dns/test", `{}`, false); errCode(w) != server.CodeCSRF {
		t.Fatalf("no CSRF: %d %s", w.Code, w.Body)
	}
	b.nreply = area.NetReply{DNS: []map[string]any{{"server": "192.0.2.53", "ok": true, "ms": 12.5}}}
	if w := b.do("POST", "/api/network/dns/test", `{}`, true); w.Code != 200 || !strings.Contains(w.Body.String(), `"ms":12.5`) || b.nets[0].Op != "dns_test" {
		t.Fatalf("test: %d %s", w.Code, w.Body)
	}
	b.nreply = area.NetReply{Code: "no_resolver"}
	if w := b.do("POST", "/api/network/dns/test", `{}`, true); w.Code < 400 {
		t.Fatalf("no resolver: %d %s", w.Code, w.Body)
	}
	testDNSFallbackRestore(t, b)
}

// testDNSFallbackRestore covers the password-guarded fallback and restore routes.
func testDNSFallbackRestore(t *testing.T, b *bed) {
	t.Helper()
	pw := `{"current_password":"` + password + `"}`
	for _, p := range []string{"fallback", "restore"} {
		if w := b.do("POST", "/api/network/dns/"+p, `{"current_password":"wrong"}`, true); errCode(w) != server.CodeBadCredentials {
			t.Fatalf("%s wrong password: %d %s", p, w.Code, w.Body)
		}
	}
	b.nreply = area.NetReply{Values: map[string]string{"dns_fallback_servers": ""}}
	sets := func() int {
		n := 0
		for _, q := range b.nets {
			if q.Op == "set" {
				n++
			}
		}
		return n
	}
	if w := b.do("POST", "/api/network/dns/fallback", pw, true); w.Code != 400 || !strings.Contains(w.Body.String(), "no_fallback") || sets() != 0 {
		t.Fatalf("no fallback: %d %s", w.Code, w.Body)
	}
	checkDNSFallbackSets(t, b, pw)
	w := b.do("POST", "/api/network/dns/restore", pw, true)
	q := b.nets[len(b.nets)-1]
	if w.Code != 200 || q.Op != "set" || len(q.Values) != 3 || q.Values["dns_mode"] != "" || q.Values["dns_primary"] != "" {
		t.Fatalf("restore: %d %s %+v", w.Code, w.Body, q)
	}
	if last := b.audits[len(b.audits)-1]; !strings.Contains(last, area.RouteDNSRestore) {
		t.Fatalf("audit: %s", last)
	}
}

// checkDNSFallbackSets: the fallback takes the first two valid servers of the list, or the default
// list when it is unset.
func checkDNSFallbackSets(t *testing.T, b *bed, pw string) {
	t.Helper()
	b.nreply = area.NetReply{Applied: true, Values: map[string]string{"dns_fallback_servers": "bad, 192.0.2.1 ,2001:db8::1,192.0.2.3"}}
	w := b.do("POST", "/api/network/dns/fallback", pw, true)
	q := b.nets[len(b.nets)-1]
	if w.Code != 200 || q.Op != "set" || q.Values["dns_mode"] != "custom" || q.Values["dns_primary"] != "192.0.2.1" || q.Values["dns_secondary"] != "2001:db8::1" {
		t.Fatalf("fallback: %d %s %+v", w.Code, w.Body, q)
	}
	b.nreply = area.NetReply{Applied: true, Values: map[string]string{}} // unset: the default list
	if w := b.do("POST", "/api/network/dns/fallback", pw, true); w.Code != 200 || b.nets[len(b.nets)-1].Values["dns_primary"] == "" {
		t.Fatalf("default list: %d %s %+v", w.Code, w.Body, b.nets[len(b.nets)-1])
	}
}
