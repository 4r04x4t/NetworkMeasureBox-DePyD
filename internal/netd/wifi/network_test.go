//go:build !router

package wifi

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestNetworkCheck(t *testing.T) {
	ok := []Network{{SSID: "café", Pass: "12345678"}, {SSID: strings.Repeat("x", 32)}, {SSID: "a", Pass: Secret(strings.Repeat("ab", 32))}}
	for _, n := range ok {
		if err := n.Check(); err != nil {
			t.Errorf("%q: %v", n.SSID, err)
		}
	}
	bad := map[string]Network{
		"empty name": {}, "33 bytes": {SSID: strings.Repeat("x", 33)}, "newline": {SSID: "a\nb"}, "DEL": {SSID: "a\x7f"},
		"short pass": {SSID: "a", Pass: "1234567"}, "64 pass": {SSID: "a", Pass: Secret(strings.Repeat("z", 64))},
		"pass newline": {SSID: "a", Pass: "12345678\n"}, "pass 8bit": {SSID: "a", Pass: "12345678é"},
	}
	for why, n := range bad {
		if n.Check() == nil {
			t.Errorf("%s accepted", why)
		}
	}
	if s := fmt.Sprintf("%v %+v", Network{SSID: "a", Pass: "secret pass"}, Network{Pass: "secret pass"}); strings.Contains(s, "secret") {
		t.Fatalf("the passphrase printed: %s", s)
	}
}

// Join sends the picked network, not the settings' one, and Current reports it.
func TestJoin(t *testing.T) {
	b := newBed(t)
	ctx := context.Background()
	if err := b.st.Join(ctx, Network{SSID: "cafe", Pass: "cafe pass 1"}); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("not running: %v", err)
	}
	b.st.Apply(ctx, Plan{Manage: "wlan9"}, nil)
	if err := b.st.Join(ctx, Network{SSID: "cafe", Pass: "short"}); !errors.Is(err, ErrPass) {
		t.Fatalf("short pass: %v", err)
	}
	if err := b.st.Join(ctx, Network{SSID: "cafe", Pass: "cafe pass 1", Hidden: true}); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(b.fake.commands(), "|")
	for _, w := range []string{"SET_NETWORK 0 ssid 63616665", `SET_NETWORK 0 psk "cafe pass 1"`, "SET_NETWORK 0 scan_ssid 1", "SELECT_NETWORK 0"} {
		if !strings.Contains(got, w) {
			t.Fatalf("missing %q in %s", w, got)
		}
	}
	b.fake.mu.Lock()
	b.fake.state = "COMPLETED"
	b.fake.mu.Unlock()
	b.st.Refresh(ctx)
	if n, on := b.st.Current(); n.SSID != "cafe" || !on {
		t.Fatalf("current %v %v", n, on)
	}
}

// A join never replaces the access point the interface serves.
func TestJoinRefusedInAPMode(t *testing.T) {
	b := newBed(t)
	ctx := context.Background()
	b.st.Apply(ctx, Plan{Manage: "wlan9", AP: &AP{SSID: "box", PSK: "box pass 12", Security: "wpa2", FreqMHz: 2437}}, nil)
	before := len(b.fake.commands())
	if err := b.st.Join(ctx, Network{SSID: "cafe", Pass: "cafe pass 1"}); !errors.Is(err, ErrAPMode) {
		t.Fatalf("AP mode: %v", err)
	}
	if len(b.fake.commands()) != before {
		t.Fatalf("a command reached wpa_supplicant: %q", b.fake.commands()[before:])
	}
}
