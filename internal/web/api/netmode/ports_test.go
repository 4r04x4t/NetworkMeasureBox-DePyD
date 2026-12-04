//go:build !router

package netmode_test

import (
	"strings"
	"testing"

	area "nmb/internal/web/api/netmode"
	"nmb/internal/web/server"
)

// NETGAPS 2: the ports are the owner's; the wired priority needs CSRF and the password before
// nmb-netd is asked; a refusal is no success; the audit names the ports.
func TestPortRoutes(t *testing.T) {
	b := newBed(t)
	if w := b.do("GET", "/api/network/lan-topology", "", false); w.Code != 401 {
		t.Fatalf("anonymous: %d", w.Code)
	}
	b.signIn()
	b.nreply = area.NetReply{Ports: []map[string]any{{"name": "eth0", "carrier": true, "speed_mbps": 1000}}}
	if w := b.do("GET", "/api/network/lan-topology", "", false); w.Code != 200 || !strings.Contains(w.Body.String(), `"speed_mbps":1000`) || b.nets[0].Op != "ports" {
		t.Fatalf("ports: %d %s", w.Code, w.Body)
	}
	body := `{"current_password":"` + password + `"}`
	if w := b.do("POST", "/api/network/enforce-wired-priority", body, false); errCode(w) != server.CodeCSRF {
		t.Fatalf("no CSRF: %d %s", w.Code, w.Body)
	}
	if w := b.do("POST", "/api/network/enforce-wired-priority", `{"current_password":"wrong"}`, true); errCode(w) != server.CodeBadCredentials {
		t.Fatalf("wrong password: %d %s", w.Code, w.Body)
	}
	if len(b.nets) != 1 {
		t.Fatalf("netd asked before the checks: %+v", b.nets)
	}
	b.nreply = area.NetReply{Code: "router_mode"}
	if w := b.do("POST", "/api/network/enforce-wired-priority", body, true); w.Code != 400 || !strings.Contains(w.Body.String(), "router_mode") {
		t.Fatalf("refused: %d %s", w.Code, w.Body)
	}
	b.nreply = area.NetReply{Applied: true, Wired: []string{"eth0"}}
	if w := b.do("POST", "/api/network/enforce-wired-priority", body, true); w.Code != 200 || !strings.Contains(w.Body.String(), `"wired":["eth0"]`) ||
		b.nets[len(b.nets)-1].Op != "wired" {
		t.Fatalf("wired: %d %s", w.Code, w.Body)
	}
	if last := b.audits[len(b.audits)-1]; last != "web_network_wired_priority:"+area.RouteWired+",eth0" {
		t.Fatalf("audit: %s (%v)", last, b.audits)
	}
}
