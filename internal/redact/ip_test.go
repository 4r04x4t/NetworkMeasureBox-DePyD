package redact_test

import (
	"strings"
	"testing"

	"nmb/internal/redact"
)

// T-17: llm over a snapshot with registered public addresses and prefix (documentation ranges:
// the precedence rule masks them), a city, SSIDs, user names, account and circuit ids and the
// box's tailnet identity: all masked; hops, unregistered documentation and resolver addresses
// kept; another shared-space address kept (KF-0309); the registered IPv6 address found in its
// full and upper-case forms.
func TestLLMSnapshot(t *testing.T) {
	n := redact.Needles{
		{Key: "public4", Value: "192.0.2.10", Kind: redact.KindPublicIP},
		{Key: "prefix6", Value: "2001:db8:1::/56", Kind: redact.KindPublicIP},
		{Key: "public6", Value: "2001:db8:5::10", Kind: redact.KindPublicIP},
		{Key: "geo.city", Value: "Ulm", Kind: redact.KindPersonal},
		{Key: "network.wifi_ssid", Value: "Q7-Home", Kind: redact.KindPersonal},
		{Key: "network.pppoe_user", Value: "dsl-q7x", Kind: redact.KindPersonal},
		{Key: "isp.account_id", Value: "ACC-4711-Q", Kind: redact.KindCircuit},
		{Key: "ts4", Value: tailscaleV4(), Kind: redact.KindTailnet},
		{Key: "tsname", Value: "tailnet.example.net", Kind: redact.KindTailnet},
	}
	text := "| wan | 192.0.2.10 | 2001:db8:1:20::5 | prefix 2001:db8:1::/56 |\n" +
		"| v6 | 2001:0DB8:0005:0000:0000:0000:0000:0010 | [2001:db8:5::10]:443 |\n" +
		"| city | Ulm | ssid Q7-Home | user dsl-q7x | acct ACC-4711-Q |\n" +
		"| ts | " + tailscaleV4() + " | tailnet.example.net | other " + sharedV4(3) + " |\n" +
		"| hops | 198.51.100.1 192.0.2.77 203.0.113.9 2001:db8:2::1 |\n"
	out := scrub(build(t, redact.ProfileLLM, n), text)
	for _, gone := range []string{"192.0.2.10", "2001:db8:1:", "0DB8:0005", "2001:db8:5::10", "Ulm",
		"Q7-Home", "dsl-q7x", "ACC-4711-Q", tailscaleV4(), "tailnet.example.net"} {
		if strings.Contains(out, gone) {
			t.Errorf("registered value #%d kept", indexOf([]string{"192.0.2.10", "2001:db8:1:", "0DB8:0005",
				"2001:db8:5::10", "Ulm", "Q7-Home", "dsl-q7x", "ACC-4711-Q", tailscaleV4(), "tailnet.example.net"}, gone))
		}
	}
	for _, kept := range []string{sharedV4(3), "198.51.100.1", "192.0.2.77", "203.0.113.9", "2001:db8:2::1"} {
		if !strings.Contains(out, kept) {
			t.Errorf("unregistered address %s masked", kept)
		}
	}
	if strings.Count(out, "[REDACTED_TAILNET]") != 2 || !strings.Contains(out, "[[REDACTED_PUBLIC_IP]]:443") {
		t.Errorf("markers: %q", out)
	}
}
