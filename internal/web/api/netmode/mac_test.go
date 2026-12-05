//go:build !router

package netmode_test

import (
	"strings"
	"testing"

	area "nmb/internal/web/api/netmode"
	"nmb/internal/web/server"
)

// NETGAPS 1: the WAN MAC routes are the owner's; the set needs CSRF, the password and a unicast
// address (or "" for the factory one) before nmb-netd is asked, and goes as a timed wan_mac change.
func TestMACRoutes(t *testing.T) {
	b := newBed(t)
	if w := b.do("GET", "/api/network/mac", "", false); w.Code != 401 {
		t.Fatalf("anonymous: %d", w.Code)
	}
	b.signIn()
	b.nreply = area.NetReply{MAC: map[string]string{"link": "eth1", "current": "02:00:00:00:00:01"}}
	if w := b.do("GET", "/api/network/mac", "", false); w.Code != 200 || !strings.Contains(w.Body.String(), `"link":"eth1"`) || b.nets[0].Op != "mac" {
		t.Fatalf("get: %d %s", w.Code, w.Body)
	}
	b.nreply = area.NetReply{Code: "no_wan_link"}
	if w := b.do("GET", "/api/network/mac", "", false); w.Code < 400 || strings.Contains(w.Body.String(), `"mac"`) {
		t.Fatalf("no WAN: %d %s", w.Code, w.Body)
	}
	body := func(mac string) string { return `{"mac":"` + mac + `","current_password":"` + password + `"}` }
	checkMACRefused(t, b, body)
	b.nreply = area.NetReply{Applied: true, ConfirmBy: 9}
	for _, mac := range []string{"02:11:22:33:44:55", ""} {
		w := b.do("POST", "/api/network/mac", body(mac), true)
		q := b.nets[len(b.nets)-1]
		if w.Code != 200 || q.Op != "set" || len(q.Values) != 1 || q.Values["wan_mac"] != mac || !strings.Contains(w.Body.String(), `"change_id":"id1"`) {
			t.Fatalf("set %q: %d %s %+v", mac, w.Code, w.Body, q)
		}
	}
	if last := b.audits[len(b.audits)-1]; !strings.Contains(last, area.RouteMACSet) || strings.Contains(last, "02:11") {
		t.Fatalf("audit: %s", last)
	}
}

// checkMACRefused: no CSRF, a multicast, zero or badly formed address and a wrong password are
// refused before nmb-netd is asked.
func checkMACRefused(t *testing.T, b *bed, body func(string) string) {
	t.Helper()
	asked := len(b.nets)
	if w := b.do("POST", "/api/network/mac", body("02:11:22:33:44:55"), false); errCode(w) != server.CodeCSRF {
		t.Fatalf("no CSRF: %d %s", w.Code, w.Body)
	}
	for _, bad := range []string{"01:00:5e:00:00:01", "00:00:00:00:00:00", "02:11:22:33:44", "02-11-22-33-44-55x", "0211.2233.4455"} {
		if w := b.do("POST", "/api/network/mac", body(bad), true); w.Code != 400 {
			t.Errorf("%s: %d %s", bad, w.Code, w.Body)
		}
	}
	if w := b.do("POST", "/api/network/mac", strings.Replace(body("02:11:22:33:44:55"), password, "wrong", 1), true); errCode(w) != server.CodeBadCredentials {
		t.Fatalf("wrong password: %d %s", w.Code, w.Body)
	}
	if len(b.nets) != asked {
		t.Fatalf("netd asked before the checks: %+v", b.nets[asked:])
	}
}
