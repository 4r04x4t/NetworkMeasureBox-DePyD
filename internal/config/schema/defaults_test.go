package schema

import (
	"encoding/json"
	"net/netip"
	"slices"
	"strings"
	"testing"
)

type defaultAddresses struct {
	Schema string `json:"$schema"`
	Format int    `json:"format"`
	Desc   string `json:"desc"`
	Ranges []struct {
		Range, Reason string
	} `json:"ranges"`
	Public []struct {
		Address, Reason string
	} `json:"public"`
	Names []struct {
		Name, Reason string
	} `json:"names"`
}

func loadDefaultAddresses(t *testing.T) defaultAddresses {
	t.Helper()
	var d defaultAddresses
	if err := json.Unmarshal(readSpec(t, "default-addresses.json"), &d); err != nil {
		t.Fatalf("default-addresses.json: %v", err)
	}
	for _, e := range append(append([]string{}, d.Desc), reasons(d)...) {
		if strings.TrimSpace(e) == "" {
			t.Fatalf("default-addresses.json: an entry without a reason")
		}
	}
	return d
}

func reasons(d defaultAddresses) []string {
	var out []string
	for _, r := range d.Ranges {
		out = append(out, r.Reason)
	}
	for _, p := range d.Public {
		out = append(out, p.Reason)
	}
	for _, n := range d.Names {
		out = append(out, n.Reason)
	}
	return out
}

// valueTexts are the texts a key's defaults hold: default and failsafe.
func valueTexts(k Key) []string {
	var out []string
	if k.HasDefault {
		out = append(out, k.Default)
	}
	if k.HasFailsafe {
		out = append(out, k.Failsafe)
	}
	return out
}

// addressTokens are the parts of a default text that parse as an IP address.
func addressTokens(text string) []netip.Addr {
	var out []netip.Addr
	for _, tok := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune(", /[]", r) }) {
		if a, err := netip.ParseAddr(tok); err == nil {
			out = append(out, a)
		}
	}
	return out
}

// TestDefaultScan is T-21 (REQ-RM-1100, REQ-RM-1101, REQ-RM-1107, REQ-PP-0146, KF-0409, QB 8): no
// default holds an address outside the documentation, private and listed public-service ranges,
// no e-mail, no ISP, country, zone, language or currency value, no shared SSID, password, box id
// or host name, and every listed public address is used.
func TestDefaultScan(t *testing.T) {
	tab := Load()
	d := loadDefaultAddresses(t)
	var ranges []netip.Prefix
	for _, r := range d.Ranges {
		ranges = append(ranges, netip.MustParsePrefix(r.Range))
	}
	public := map[netip.Addr]bool{}
	for _, p := range d.Public {
		public[netip.MustParseAddr(p.Address)] = false
	}
	for _, k := range tab.Keys() {
		if k.Type == "ipv4mask" {
			continue // a dotted netmask is no address
		}
		for _, text := range valueTexts(k) {
			scanDefault(t, k, text, ranges, public)
		}
	}
	for a, used := range public {
		if !used {
			t.Errorf("default-addresses.json lists %v, which no default uses", a)
		}
	}
	checkHostDefaults(t, tab, d)
	checkReviewedTexts(t, tab)
}

// fixedGrammar are the types whose texts cannot hold a site, ISP, country or person text.
func fixedGrammar() []string {
	return []string{"bool", "int", "float", "enum", "list<enum>", "port", "list<port>", "ipv4", "ipv6", "cidr4",
		"cidr6", "ipv4mask", "ip"}
}

// reviewedTextDefaults are the non-empty defaults of every other type, each read for site, ISP,
// country, zone, language, currency and personal text (T-21, review round 1): none holds any.
// A new or changed text default fails until it is reviewed and listed here.
func reviewedTextDefaults() map[string]string {
	return map[string]string{
		"data_cap.by_type":              "{}",
		"iperf.schedule_cron":           "0 */12 * * *",
		"logging.file_path":             "/var/log/nmb/nmb_developer.log",
		"network.bridge_interface":      "br0",
		"network.detection_targets":     "1.1.1.1,8.8.8.8,9.9.9.9",
		"network.dhcp_lease_time":       "12h",
		"network.dns_fallback_servers":  "1.1.1.1,8.8.8.8,9.9.9.9,208.67.222.222",
		"network.measurement_interface": "wan",
		"network.wifi_country_code":     "auto",
		"openvpn.dns":                   "1.1.1.1,2606:4700:4700::1111",
		"port_forward.rules":            "[]",
		"probe.targets":                 "1.1.1.1,8.8.8.8,9.9.9.9,185.222.222.222",
		"proxy.dns":                     "1.1.1.1,2606:4700:4700::1111",
		"smtp.host":                     "localhost",
		"speedtest.schedule_cron":       "0 * * * *",
		"system.data_dir":               "/var/lib/nmb",
		"system.log_dir":                "/var/log/nmb",
		"system.run_dir":                "/run/nmb",
		"uplink_trust.networks":         "[]",
		"usb_uplink.interface":          "auto",
		"web.admin_username":            "admin",
		"web.theme":                     "amoled",
		"web.tls_cert":                  "server.crt",
		"web.tls_key":                   "server.key",
		"wifi_uplink.interface":         "auto",
		"wireguard.dns":                 "1.1.1.1,2606:4700:4700::1111",
	}
}

func checkReviewedTexts(t *testing.T, tab *Table) {
	t.Helper()
	want := reviewedTextDefaults()
	for _, k := range tab.Keys() {
		if slices.Contains(fixedGrammar(), k.Type) {
			continue
		}
		for _, text := range valueTexts(k) {
			if v, ok := want[k.Name]; text != "" && (!ok || v != text) {
				t.Errorf("%s: the text default %q is not a reviewed one (T-21)", k.Name, text)
			}
		}
	}
}

func scanDefault(t *testing.T, k Key, text string, ranges []netip.Prefix, public map[netip.Addr]bool) {
	t.Helper()
	if strings.Contains(text, "@") {
		t.Errorf("%s: the default holds an e-mail address", k.Name)
	}
	if k.Class == ClassSecret && text != "" {
		t.Errorf("%s: a secret has a default value", k.Name)
	}
	for _, a := range addressTokens(text) {
		if _, listed := public[a]; listed {
			public[a] = true
			continue
		}
		if !slices.ContainsFunc(ranges, func(p netip.Prefix) bool { return p.Contains(a) }) {
			t.Errorf("%s: the default address %v is neither in a listed range nor a listed public service", k.Name, a)
		}
	}
}

// checkHostDefaults: host names in defaults are only the listed names; the site- and person-tied
// keys have no default value; the per-box values are generated.
func checkHostDefaults(t *testing.T, tab *Table, d defaultAddresses) {
	t.Helper()
	var names []string
	for _, n := range d.Names {
		names = append(names, n.Name)
	}
	for _, k := range tab.Keys() {
		for _, tok := range hostDefaultNames(k) {
			if !slices.Contains(names, tok) {
				t.Errorf("%s: the default host name %q is not listed", k.Name, tok)
			}
		}
	}
	checkNoSharedDefaults(t, tab)
}

// hostDefaultNames are the host names (not addresses) in the default of a host or hostport key.
func hostDefaultNames(k Key) []string {
	base := strings.TrimSuffix(strings.TrimPrefix(k.Type, "list<"), ">")
	if (base != "host" && base != "hostport") || !k.HasDefault {
		return nil
	}
	var out []string
	for _, tok := range strings.Split(k.Default, ",") {
		if _, err := netip.ParseAddr(tok); tok != "" && err != nil {
			out = append(out, tok)
		}
	}
	return out
}

// checkNoSharedDefaults: the site- and person-tied keys have no default value; the per-box
// values are generated; the reserved sections hold nothing.
func checkNoSharedDefaults(t *testing.T, tab *Table) {
	t.Helper()
	for _, name := range emptyDefaultKeys() {
		if k, _ := tab.Lookup(name); !k.HasDefault || k.Default != "" {
			t.Errorf("%s: the default must be \"\" (no ISP, DynDNS, Telegram, mail, country, zone or language default)", name)
		}
	}
	for _, name := range []string{"network.wifi_ssid", "network.wifi_psk", "web.admin_password_hash", "system.box_id",
		"tailscale.hostname"} {
		if k, _ := tab.Lookup(name); k.HasDefault || k.DefaultRule != RuleGenerated {
			t.Errorf("%s: shared between boxes: must be generated per box (KF-0409, O-F04-007)", name)
		}
	}
	if s, ok := tab.Section("remote_hub"); !ok || !s.Reserved {
		t.Errorf("[remote_hub] must be a reserved section with nothing built in (REQ-PP-0146)")
	}
	for _, k := range tab.Keys() {
		if k.Section == "remote_hub" || k.Section == "sandbox" || k.Section == "addons" {
			t.Errorf("%s: a reserved section has no keys yet", k.Name)
		}
	}
}

func emptyDefaultKeys() []string {
	return []string{"isp.name", "isp.network_operator", "isp.account_id", "isp.circuit_id", "isp.connection_type",
		"system.country", "system.time_zone", "web.language", "smtp.from_addr", "smtp.to_addrs", "smtp.user",
		"telegram.token", "telegram.allowed_chat_ids", "duckdns.domain", "duckdns.token", "collector.url",
		"collector.token", "collector.case_id", "network.pppoe_user", "network.pppoe_service_name",
		"wifi_uplink.ssid", "guest_wifi.ssid", "iperf.target_host", "speedtest.server_host",
		"speedtest.user_agent", "logging.remote_target"}
}
