//go:build !router

package ts

import (
	"strings"
	"testing"

	"nmb/internal/tailscale"
)

// TS-UI: open_urls only for a running box, its 100.64/10 address and a checked MagicDNS name.
func TestOpenURLs(t *testing.T) {
	ip, name, bad := "100.101.102.103", "nmb.tail1234.ts.net", "evil.com/<x>"
	a := &Area{d: Deps{WebPort: 8080}}
	got := a.openURLs(tailscale.Status{State: tailscale.StateRunning, IPv4: &ip, DNSName: &name})
	if strings.Join(got, " ") != "http://100.101.102.103:8080/ http://nmb.tail1234.ts.net:8080/" {
		t.Fatalf("%v", got)
	}
	other := "192.168.1.5"
	if got := a.openURLs(tailscale.Status{State: tailscale.StateRunning, IPv4: &other, DNSName: &bad}); len(got) != 0 {
		t.Fatalf("%v", got)
	}
	if got := a.openURLs(tailscale.Status{State: tailscale.StateStopped, IPv4: &ip}); len(got) != 0 {
		t.Fatalf("stopped: %v", got)
	}
}
