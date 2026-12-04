package botstat

import (
	"strings"
	"testing"
)

// An answer from nmbd is held to its form: code-shaped words, counts and ports in range.
func TestCheck(t *testing.T) {
	good := []interface{ Check() bool }{
		Wifi{State: "ok", Radios: 1, Station: "connected", FreqMHz: 5180}, Wifi{State: Unavailable},
		VPN{WireGuard: Server{State: "on", Port: 51820, Peers: 2}, OpenVPN: Server{State: "stopped"}},
		Adblock{State: "paused", Lists: 3}, Dyndns{}, Dyndns{Enabled: true, Provider: "duckdns", Result: "bad_answer", LastTS: 1},
		Drivers{Known: true, MissingFirmware: 2},
	}
	for _, g := range good {
		if !g.Check() {
			t.Errorf("refused %+v", g)
		}
	}
	bad := []interface{ Check() bool }{
		Wifi{}, Wifi{State: "My Home Net"}, Wifi{State: "ok", Radios: -1}, Wifi{State: "ok", Station: "<b>"},
		VPN{WireGuard: Server{State: "on", Port: 70000}, OpenVPN: Server{State: "on"}}, VPN{WireGuard: Server{State: "on"}},
		Adblock{State: "on", Lists: 1 << 20}, Adblock{State: strings.Repeat("a", 33)},
		Dyndns{Provider: "x.example.org"}, Dyndns{LastTS: -1}, Drivers{Unbound: -1},
	}
	for _, b := range bad {
		if b.Check() {
			t.Errorf("took %+v", b)
		}
	}
	if len(Verbs()) != 5 {
		t.Fatal(Verbs())
	}
}
