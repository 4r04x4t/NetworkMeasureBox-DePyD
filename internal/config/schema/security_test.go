package schema

import (
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"sort"
	"testing"
)

// accessKeyList is F-04a 3.9.2's list of access keys with the amendments: B3 replaces
// share_wireguard by share_wireguard_qr and share_wireguard_conf, B14 adds usb_copy_enabled.
func accessKeyList() []string {
	return []string{
		"web.auth_enabled", "web.admin_username", "web.admin_password_hash", "web.host", "web.port",
		"web.public_results", "web.tls_enabled", "web.host_names",
		"collector.enabled", "collector.url", "collector.token", "collector.share_diagnostics",
		"collector.allow_remote_control",
		"telegram.enabled", "telegram.token", "telegram.allowed_chat_ids", "telegram.share_wireguard_qr",
		"telegram.share_wireguard_conf", "telegram.share_openvpn", "telegram.share_wifi_password",
		"port_forward.enabled", "port_forward.rules", "port_forward.upnp",
		"wireguard.enabled", "wireguard.public_endpoint", "openvpn.enabled", "openvpn.public_endpoint",
		"proxy.enabled", "proxy.auth_enabled", "proxy.username", "proxy.password",
		"tailscale.enabled", "tailscale.auth_key", "duckdns.enabled", "duckdns.domain", "duckdns.token",
		"logging.remote_target", "smtp.host", "smtp.to_addrs", "smtp.tls", "uplink_trust.networks",
		// split round, O-F04-003
		"network.wifi_security", "network.wifi_psk", "proxy.tls_enabled", "web.tls_cert", "web.tls_key", "web.trusted_interfaces",
		"tailscale.advertise_exit_node", "tailscale.accept_routes", "ooni.enabled",
		"storage.usb_copy_enabled", // B14
		"firewall.enforce",         // N-02b: the firewall decides who reaches the box
	}
}

// secretKeys are the 13 keys of class S (F-04a 3.5 with O-F04-144).
func secretKeys() []string {
	return []string{"collector.token", "duckdns.token", "guest_wifi.password", "network.pppoe_password",
		"network.wifi_psk", "proxy.password", "smtp.password", "tailscale.auth_key", "telegram.backup_passphrase",
		"telegram.token", "web.admin_password", "web.admin_password_hash", "wifi_uplink.password"}
}

// personalKeys are the 41 keys of class I (F-04a 3.5 with O-F04-144, O-F04-145, O-F04-155).
func personalKeys() []string {
	return []string{"collector.case_id", "collector.url", "duckdns.custom_ip", "duckdns.custom_ipv6", "duckdns.domain",
		"guest_wifi.ssid", "iperf.extra_servers", "iperf.target_host", "isp.account_id", "isp.circuit_id",
		"logging.remote_target", "network.detection_targets", "network.dns_fallback_servers", "network.dns_primary",
		"network.dns_secondary", "network.pppoe_user", "network.wan2_gateway", "network.wan2_ip", "network.wan2_mac",
		"network.wan_gateway", "network.wan_ip", "network.wan_mac", "network.wifi_ssid", "openvpn.dns",
		"openvpn.public_endpoint", "probe.targets", "proxy.dns", "proxy.username", "smtp.from_addr", "smtp.to_addrs",
		"smtp.user", "speedtest.librespeed_servers", "system.box_id", "tailscale.hostname", "telegram.allowed_chat_ids", "uplink_trust.networks",
		"web.admin_username", "web.host", "web.host_names", "wifi_uplink.ssid", "wireguard.dns",
		"wireguard.public_endpoint"}
}

func sorted(s []string) []string {
	out := slices.Clone(s)
	sort.Strings(out)
	return out
}

func keysWhere(tab *Table, f func(Key) bool) []string {
	var out []string
	for _, k := range tab.Keys() {
		if f(k) {
			out = append(out, k.Name)
		}
	}
	return sorted(out)
}

// TestAccessKeys (F-04a 3.9.2, O-F04-127, O-F04-157, O-F04-177): exactly the keys of the list
// carry the mark (a mark moved to another key fails), and each is written only from api, cli and
// the named exceptions.
func TestAccessKeys(t *testing.T) {
	tab := Load()
	if got, want := keysWhere(tab, func(k Key) bool { return k.AccessKey }), sorted(accessKeyList()); !slices.Equal(got, want) {
		t.Errorf("access keys %v, want the list of 3.9.2 with B3 and B14 %v", got, want)
	}
	if len(accessKeyList()) != 52 {
		t.Errorf("the list holds %d keys, want 52", len(accessKeyList()))
	}
	exceptions := map[string][]string{
		"network.wifi_psk":        {"api", "cli", "firststart"},
		"web.admin_password_hash": {"api", "cli", "firststart", "migration"},
		"uplink_trust.networks":   {"api", "cli", "firststart", "migration"},
		// SETTINGS-ALL: the web page never widens its own trust; root's file or the CLI only
		"web.trusted_interfaces": {"cli"},
		// N-02b: the firewall is switched on from root's file or the CLI only
		"firewall.enforce": {"cli"},
	}
	for _, name := range accessKeyList() {
		k, _ := tab.Lookup(name)
		want := exceptions[name]
		if want == nil {
			want = []string{"api", "cli"}
		}
		if !slices.Equal(k.Writers, want) {
			t.Errorf("%s: writers %v, want %v", name, k.Writers, want)
		}
	}
}

// TestClasses (F04a-R13, O-F04-144, O-F04-145, O-F04-155): exactly these keys are secret and
// personal; every active secret key is a Secret in the typed structs (C01-R04), no other key is.
func TestClasses(t *testing.T) {
	tab := Load()
	if got := keysWhere(tab, func(k Key) bool { return k.Class == ClassSecret }); !slices.Equal(got, sorted(secretKeys())) {
		t.Errorf("secret keys %v, want %v", got, sorted(secretKeys()))
	}
	if got := keysWhere(tab, func(k Key) bool { return k.Class == ClassPersonal }); !slices.Equal(got, sorted(personalKeys())) {
		t.Errorf("personal keys %v, want %v", got, sorted(personalKeys()))
	}
	src, err := os.ReadFile("spec_gen.go")
	if err != nil {
		t.Fatal(err)
	}
	field := regexp.MustCompile(`(?m)^\t\w+\s+Secret\s+// ([a-z0-9_]+\.[a-z0-9_]+)$`)
	var typed []string
	for _, m := range field.FindAllSubmatch(src, -1) {
		typed = append(typed, string(m[1]))
	}
	want := keysWhere(tab, func(k Key) bool { return k.Class == ClassSecret && k.Status == StatusActive })
	if !slices.Equal(sorted(typed), want) {
		t.Errorf("Secret fields %v, want the active secret keys %v", sorted(typed), want)
	}
}

// TestSecurityRows pins the rows whose values keep the box closed (review round 1): a change to
// one of them must change this test, not only keys.json and the generated file.
func TestSecurityRows(t *testing.T) {
	tab := Load()
	shareOff := func(k Key) bool { return k.HasDefault && k.Default == "false" } // B3, F-04a 3.5.12
	cases := []struct {
		name, want string
		ok         func(Key) bool
	}{
		{"telegram.share_wireguard_qr", "default false", shareOff},
		{"telegram.share_wireguard_conf", "default false", shareOff},
		{"telegram.share_openvpn", "default false", shareOff},
		{"telegram.share_wifi_password", "default false", shareOff},
		{"web.auth_enabled", "default true (3.5.13)", func(k Key) bool { return k.Default == "true" }},
		{"usb_import.enabled", "failsafe false (REQ-CL-0052, 3.4.2)", func(k Key) bool {
			v, ok := k.FailsafeValue()
			return ok && v == "false"
		}},
		{"telegram.token", "type telegram_token", func(k Key) bool { return k.Type == "telegram_token" }},
		{"collector.url", "https only (Q-O21, O-F04-133)", func(k Key) bool { return slices.Equal(k.Schemes, []string{"https"}) }},
		{"web.admin_password", "written by migration only (3.11.4, O-F04-182)", func(k Key) bool {
			return slices.Equal(k.Writers, []string{"migration"}) && k.WriteRule == "migration_only"
		}},
		{"web.terminal_enabled", "compat-ignored with no writer (3.9.2)", func(k Key) bool {
			return len(k.Writers) == 0 && k.WriteRule == "" && k.Status == StatusCompatIgnored
		}},
		{"speedtest.ookla_terms_accepted", "written through api only", func(k Key) bool { return slices.Equal(k.Writers, []string{"api"}) }},
	}
	for _, tc := range cases {
		if k, ok := tab.Lookup(tc.name); !ok || !tc.ok(k) {
			t.Errorf("%s: want %s: %+v", tc.name, tc.want, k)
		}
	}
}

// TestSecurityDefaults (review round 2) pins the defaults that keep the box closed against this
// test's own table, not against keys.json or the generated file.
func TestSecurityDefaults(t *testing.T) {
	tab := Load()
	want := map[string]string{
		"proxy.auth_enabled":            "false", // config.py@ad3758c:420
		"web.auth_enabled":              "true",  // 3.5.13
		"telegram.share_wireguard_qr":   "false", // B3
		"telegram.share_wireguard_conf": "false",
		"telegram.share_openvpn":        "false",
		"telegram.share_wifi_password":  "false",
		"web.terminal_enabled":          "false",
	}
	for name, v := range want {
		k, ok := tab.Lookup(name)
		if !ok || !k.HasDefault || k.Default != v {
			t.Errorf("%s: default %q (has %v), want %q", name, k.Default, k.HasDefault, v)
		}
	}
}

// TestDecisionWriters (O-F04-164): a data-cap decision is the owner's choice; no copy, USB
// import or restore writes it.
func TestDecisionWriters(t *testing.T) {
	tab := Load()
	want := []string{"api", "bot", "cli", "reset", "revert"}
	for _, link := range []string{"lag", "usb", "wifi", "wired"} {
		name := "data_cap.decision_" + link
		k, ok := tab.Lookup(name)
		if !ok || !slices.Equal(sorted(k.Writers), want) {
			t.Errorf("%s: writers %v, want %v", name, k.Writers, want)
		}
		for _, w := range []string{"bootcopy", "usb", "restore"} {
			if slices.Contains(k.Writers, w) {
				t.Errorf("%s: writer %s must be refused", name, w)
			}
		}
	}
}

// TestClassPReasons (O-F04-145): the keys of a person's own addresses that stay class P carry
// the reason in keys.json.
func TestClassPReasons(t *testing.T) {
	var f struct {
		Keys map[string]struct {
			Class string `json:"class"`
			Desc  string `json:"desc"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(readSpec(t, "keys.json"), &f); err != nil {
		t.Fatal(err)
	}
	reason := regexp.MustCompile(`class P: [a-z].*, a generic default \(O-F04-145\)`)
	for _, name := range []string{"network.gateway_ip", "network.dhcp_range_start", "network.dhcp_range_end",
		"wireguard.subnet", "wireguard.subnet_ipv6", "openvpn.subnet", "openvpn.subnet_ipv6"} {
		if k := f.Keys[name]; k.Class != string(ClassPlain) || !reason.MatchString(k.Desc) {
			t.Errorf("%s: class %q, desc %q: no reason for class P", name, k.Class, k.Desc)
		}
	}
}
