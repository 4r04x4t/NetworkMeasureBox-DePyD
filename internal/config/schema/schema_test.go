package schema

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"nmb/internal/config/schema/internal/keysgen"
	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

// specDir is spec/config, read from the package folder the tests run in.
func specDir() string { return filepath.Join("..", "..", "..", "spec", "config") }

func readSpec(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(specDir(), name)) // #nosec G304 -- a spec file of this repository, named by the test
	if err != nil {
		t.Fatalf("reading spec/config/%s: %v", name, err)
	}
	return b
}

// TestGeneratedFileIsFresh is the drift check of F04a-R24: the committed spec_gen.go equals a
// fresh run of the generator over spec/config.
func TestGeneratedFileIsFresh(t *testing.T) {
	spec, err := keysgen.Parse(readSpec(t, "keys.json"), readSpec(t, "rules.json"), readSpec(t, "codes.json"))
	if err != nil {
		t.Fatalf("parsing spec/config: %v", err)
	}
	want, err := keysgen.Generate(spec)
	if err != nil {
		t.Fatalf("generating: %v", err)
	}
	got, err := os.ReadFile("spec_gen.go")
	if err != nil {
		t.Fatalf("reading spec_gen.go: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("spec_gen.go differs from a fresh run of the generator: run go run ./internal/config/schema/gen")
	}
}

// keyCount is T-20's number (F-04a 3.5.25): 247 keys at 11f8cd9; B3 replaces share_wireguard by
// share_wireguard_qr and share_wireguard_conf (248); B13 adds [isp] example_values_confirmed (249);
// B14 adds [storage] usb_copy_enabled (250); M-04b adds [speedtest] schedule_quiet and
// schedule_jitter_pct (252); M-17 adds the eight librespeed_* keys of [speedtest] (260);
// later packages up to 267; N-07 adds [wifi] manage (268).
const keyCount = 278 // S-13b: collector.fingerprint; USBUP: usb_uplink.priority; SEC-FLOOD: 6 firewall keys and telegram.alert_on_flood; M-13: ooni.schedule_cron

// sectionCounts are 3.5.25's counts per section with the amendments: [telegram] 12+1 (B3), [isp]
// 9+1 (B13), [storage] 3+1 (B14).
func sectionCounts() map[string]int {
	return map[string]int{"system": 8, "network": 57, "guest_wifi": 7, "probe": 6, "traffic_gate": 6,
		"speedtest": 32, "iperf": 14, "isp": 10, "smtp": 8, "telegram": 19, "web": 16, "logging": 10, "ooni": 2,
		"usb_import": 1, "collector": 8, "duckdns": 8, "wireguard": 6, "openvpn": 7, "proxy": 8, "tailscale": 6,
		"wifi_uplink": 5, "usb_uplink": 4, "storage": 4, "wifi_share": 3, "data_cap": 11, "port_forward": 3,
		"uplink_trust": 1, "wifi": 1}
}

// TestKeyTableComplete is T-20 (REQ-CT-0008, REQ-RM-0149): the count of 3.5.25 with the
// amendments, every Python key of config.py@ad3758c, every key with type, default, class, owner
// and doc.
func TestKeyTableComplete(t *testing.T) {
	tab := Load()
	if tab.Len() != keyCount {
		t.Errorf("%d keys, want %d (F-04a 3.5.25 with B3, B13, B14)", tab.Len(), keyCount)
	}
	got := map[string]int{}
	for _, k := range tab.Keys() {
		got[k.Section]++
	}
	for sec, n := range sectionCounts() {
		if got[sec] != n {
			t.Errorf("[%s] has %d keys, want %d", sec, got[sec], n)
		}
	}
	for _, name := range pythonKeys(t) {
		if _, ok := tab.Lookup(name); !ok {
			t.Errorf("the Python key %s is not in keys.json", name)
		}
	}
	for _, k := range tab.Keys() {
		checkRowComplete(t, k)
	}
}

func checkRowComplete(t *testing.T, k Key) {
	t.Helper()
	owner := regexp.MustCompile(`^[A-Z][A-Z0-9]?-[0-9]{2}$`)
	switch {
	case k.Type == "" || k.Class == "" || !owner.MatchString(k.Owner):
		t.Errorf("%s: type %q class %q owner %q", k.Name, k.Type, k.Class, k.Owner)
	case k.Doc != "config."+k.Name:
		t.Errorf("%s: doc %q", k.Name, k.Doc)
	case k.Python == "":
		t.Errorf("%s: no python reference", k.Name)
	}
	needsDefault := k.Status == StatusActive || (k.Status == StatusCompatIgnored && k.Name != "web.admin_password")
	if needsDefault && !k.HasDefault && k.DefaultRule == "" {
		t.Errorf("%s: no default and no default rule", k.Name)
	}
	if k.MayWrite("collector") {
		t.Errorf("%s: the collector channel may never write a setting (O-F04-178)", k.Name)
	}
}

func pythonKeys(t *testing.T) []string {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "python-keys-ad3758c.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if line := strings.TrimSpace(sc.Text()); line != "" && !strings.HasPrefix(line, "#") {
			out = append(out, line)
		}
	}
	if len(out) != 226 {
		t.Fatalf("testdata lists %d Python keys, want 226 (F-04a 3.5)", len(out))
	}
	return out
}

// TestAmendments checks the orchestrator's decisions of 2026-11-12 in the table: B3, B13, B14, B26.
func TestAmendments(t *testing.T) {
	tab := Load()
	if _, ok := tab.Lookup("telegram.share_wireguard"); ok {
		t.Errorf("B3: share_wireguard is replaced by share_wireguard_qr and share_wireguard_conf")
	}
	for _, name := range []string{"telegram.share_wireguard_qr", "telegram.share_wireguard_conf",
		"telegram.share_openvpn", "telegram.share_wifi_password", "isp.example_values_confirmed",
		"storage.usb_copy_enabled"} {
		k, ok := tab.Lookup(name)
		if !ok || k.Type != "bool" || k.Class != ClassPlain || !slices.Equal(k.Writers, []string{"api", "cli"}) {
			t.Errorf("%s: %+v", name, k)
		}
	}
	usb, _ := tab.Lookup("storage.usb_copy_enabled")
	if v, _ := usb.FailsafeValue(); usb.Default != "true" || v != "false" || !usb.AccessKey || usb.Owner != "C-08" {
		t.Errorf("B14: usb_copy_enabled default true, failsafe false, access key, owner C-08: %+v", usb)
	}
	if e, _ := tab.Lookup("speedtest.automated_engine"); e.Default != "all" {
		t.Errorf("B26: automated_engine default %q, want all", e.Default)
	}
	if d := Defaults(); d.Speedtest.AutomatedEngine != SpeedtestAutomatedEngineAll || !d.Storage.USBCopyEnabled {
		t.Errorf("Defaults() does not follow B26 and B14: %v %v", d.Speedtest.AutomatedEngine, d.Storage.USBCopyEnabled)
	}
}
