package redact_test

import (
	"nmb/internal/redact"
	"strings"
	"testing"

	"nmb/internal/redact/redacttest"
	"nmb/internal/testbed/host"
)

// T-47: one planted value of every kind through each profile, masked or kept exactly as the
// table of 4.7 says, cell by cell.
func TestProfileMatrix(t *testing.T) {
	sec := host.Secrets(t)
	type plant struct {
		kind  redact.Kind
		value string
	}
	plants := []plant{
		{redact.KindSecret, sec.New()}, {redact.KindChat, "4242424242"}, {redact.KindCircuit, "CIRCUIT-77Q"},
		{redact.KindDDNS, "myhome-q7"}, {redact.KindPersonal, "Bobby Q."}, {redact.KindEmail, "box-owner"},
		{redact.KindSite, "probe.site.example.net"}, {redact.KindPublicIP, "192.0.2.10"},
		{redact.KindTailnet, tailscaleV4()}, {redact.KindTailnet, tailscaleV6()},
		{redact.KindTailnet, "tailnet.example.net"},
	}
	var needles redact.Needles
	var text strings.Builder
	for _, pl := range plants {
		needles = append(needles, redact.Needle{Key: pl.kind.String(), Value: pl.value, Kind: pl.kind})
		text.WriteString("v=" + pl.value + " |\n")
	}
	text.WriteString("mac " + docMAC(1) + " |\n")
	want := map[redact.Profile]map[redact.Kind]bool{ // true: masked
		redact.ProfileLog:      {redact.KindSite: false, redact.KindPublicIP: false, redact.KindTailnet: false, redact.KindMAC: false},
		redact.ProfileSupport:  {redact.KindSite: false, redact.KindPublicIP: false, redact.KindTailnet: true, redact.KindMAC: false},
		redact.ProfileLLM:      {redact.KindSite: true, redact.KindPublicIP: true, redact.KindTailnet: true, redact.KindMAC: true},
		redact.ProfileSelftest: {redact.KindSite: false, redact.KindPublicIP: true, redact.KindTailnet: false, redact.KindMAC: false},
	}
	for _, p := range allProfiles() {
		out := scrub(build(t, p, needles), text.String())
		for _, pl := range append(plants, plant{redact.KindMAC, docMAC(1)}) {
			masked, listed := want[p][pl.kind]
			if !listed {
				masked = true
			}
			if got := !strings.Contains(out, pl.value); got != masked {
				t.Errorf("profile %s, kind %s: masked %v, want %v", p, pl.kind, got, masked)
			}
			if p.Masks(pl.kind) != masked {
				t.Errorf("profile %s, kind %s: Masks says %v", p, pl.kind, p.Masks(pl.kind))
			}
		}
	}
}

// T-06: private, shared-space, link-local, ULA and documentation addresses stay in every
// profile; MACs stay in log, support and selftest.
func TestUnregisteredAddressesKept(t *testing.T) {
	addrs := []string{addr4(10, 1, 2, 3), addr4(192, 168, 1, 1), sharedV4(9), addr4(169, 254, 0, 5), ula(5), linkLocal() + "1",
		"192.0.2.77", "2001:db8::77", "::1", "127.0.0.1"}
	text := strings.Join(addrs, " ") + " " + docMAC(3) + " " + docMACDash(3)
	needles := redact.Needles{{Key: "ip", Value: "192.0.2.10", Kind: redact.KindPublicIP}}
	for _, p := range allProfiles() {
		out := scrub(build(t, p, needles), text)
		for _, a := range addrs {
			if !strings.Contains(out, a) {
				t.Errorf("profile %s dropped the unregistered address #%d", p, indexOf(addrs, a))
			}
		}
		if p != redact.ProfileLLM && !strings.Contains(out, docMAC(3)) {
			t.Errorf("profile %s did not keep a MAC", p)
		}
	}
}

func indexOf(list []string, s string) int {
	for i, x := range list {
		if x == s {
			return i
		}
	}
	return -1
}

// T-24: self-test text: no secret, no registered public address; the box's Tailscale address
// and tailnet name kept.
func TestSelftestProfile(t *testing.T) {
	sec := host.Secrets(t)
	n := redact.Needles{{Key: "web.admin_password_hash", Value: sec.New(), Kind: redact.KindSecret},
		{Key: "public", Value: "198.51.100.20", Kind: redact.KindPublicIP},
		{Key: "ts", Value: tailscaleV4(), Kind: redact.KindTailnet},
		{Key: "tsname", Value: "tailnet.example.net", Kind: redact.KindTailnet}}
	text := "config ok: hash " + n[0].Value + ", wan 198.51.100.20, tailscale " + tailscaleV4() +
		" (tailnet.example.net)"
	out := scrub(build(t, redact.ProfileSelftest, n), text)
	redacttest.NoLeak(t, []byte(out), n[:1], redacttest.MinPart)
	redacttest.NoLeak(t, []byte(out), n[1:2], 0) // an address: the whole value only
	if !strings.Contains(out, tailscaleV4()) || !strings.Contains(out, "tailnet.example.net") {
		t.Errorf("selftest dropped the box's Tailscale identity")
	}
}

// T-45: a value equal to its key's default is no needle; other values are; a generated box_id
// is always one; kind site is masked only in llm.
func TestSettingsNeedlesSkipDefaults(t *testing.T) {
	settings := []redact.Setting{
		{Key: "web.admin_username", Value: "admin", Default: "admin", Class: redact.ClassPersonal, Kind: redact.KindPersonal},
		{Key: "probe.targets", Value: "203.0.113.9", Default: "203.0.113.9", Class: redact.ClassPersonal, Kind: redact.KindSite},
		{Key: "isp.account_id", Value: "ACC-4711", Default: "", Class: redact.ClassPersonal, Kind: redact.KindCircuit},
		{Key: "box.box_id", Value: "box-q7x", Class: redact.ClassPersonal, Kind: redact.KindSite},
		{Key: "web.port", Value: "8080", Default: "80", Class: redact.ClassPlain},
	}
	n := redact.SettingsNeedles(settings)
	if len(n) != 2 || n[0].Key != "isp.account_id" || n[1].Key != "box.box_id" {
		t.Fatalf("needles %v, want isp.account_id and box.box_id", keysOf(n))
	}
	text := "admin 203.0.113.9 ACC-4711 box-q7x 8080"
	for _, p := range allProfiles() {
		out := scrub(build(t, p, n), text)
		if !strings.Contains(out, "admin 203.0.113.9") || strings.Contains(out, "ACC-4711") {
			t.Errorf("profile %s: defaults masked or a set value kept", p)
		}
		if strings.Contains(out, "box-q7x") != (p != redact.ProfileLLM) {
			t.Errorf("profile %s: site value masked %v", p, !strings.Contains(out, "box-q7x"))
		}
	}
}

func keysOf(n redact.Needles) []string {
	var out []string
	for _, x := range n {
		out = append(out, x.Key)
	}
	return out
}
