package profile

import (
	"net/netip"
	"strings"
	"testing"

	"nmb/internal/testbed/host"
	"nmb/internal/wg/wgkey"
)

func TestMain(m *testing.M) { host.Main(m) }

// The VPN addresses must be private (F-04a), so they are built from bytes, not taken from the
// documentation blocks: 10.8.0.2 and fd42:42:42::2, the F-04a defaults' first peer.
var (
	peer4 = netip.AddrFrom4([4]byte{10, 8, 0, 2})
	peer6 = netip.AddrFrom16([16]byte{0xfd, 0x42, 0, 0x42, 0, 0x42, 15: 2})
)

func key(b byte) wgkey.Key {
	var k wgkey.Key
	for i := range k {
		k[i] = b
	}
	return k
}

func input() Input {
	priv := key(1)
	return Input{Name: "phone-1", PrivateKey: &priv, IPv4: peer4, IPv6: peer6,
		DNS: []netip.Addr{netip.MustParseAddr("192.0.2.53"), netip.MustParseAddr("2001:db8::53")}, ServerKey: key(2), PSK: key(3),
		Endpoint: Endpoint{Host: "192.0.2.10", Port: 51820}}
}

// T-PROF-1 (vector): the exact text for fixed inputs, with its final line end.
func TestVector(t *testing.T) {
	got, err := Write(input())
	want := "# NetworkMeasureBox WireGuard client phone-1\n[Interface]\n" +
		"PrivateKey = " + key(1).Reveal() + "\nAddress = " + peer4.String() + "/32, " + peer6.String() + "/128\n" +
		"DNS = 192.0.2.53, 2001:db8::53\n\n[Peer]\nPublicKey = " + key(2).Reveal() + "\n" +
		"PresharedKey = " + key(3).Reveal() + "\nEndpoint = 192.0.2.10:51820\n" +
		"AllowedIPs = 0.0.0.0/0, ::/0\nPersistentKeepalive = 25\n"
	if err != nil || string(got) != want {
		t.Fatalf("%v\n%s", err, got)
	}
}

// T-PROF-2..6: IPv6 endpoint in brackets, a DNS name with an external port, no DNS line for an
// empty list, no PrivateKey line for a device's own key, no endpoint refused (no placeholder).
func TestVariants(t *testing.T) {
	in := input()
	in.Endpoint = Endpoint{Host: "2001:db8::10", Port: 51820}
	if b, _ := Write(in); !strings.Contains(string(b), "Endpoint = [2001:db8::10]:51820\n") {
		t.Fatal("ipv6 endpoint")
	}
	in.Endpoint, in.DNS, in.PrivateKey = Endpoint{Host: "box.example", Port: 4500}, nil, nil
	b, _ := Write(in)
	if s := string(b); !strings.Contains(s, "Endpoint = box.example:4500\n") || strings.Contains(s, "DNS") || strings.Contains(s, "PrivateKey") {
		t.Fatalf("variant:\n%s", s)
	}
	in.Endpoint = Endpoint{}
	if _, err := Write(in); err != ErrNoEndpoint {
		t.Fatal("no endpoint accepted")
	}
	for _, h := range []string{"-x.example", "a b", "evil\nPostUp = sh", "2001:db8::1%eth0", ""} {
		in.Endpoint = Endpoint{Host: h, Port: 1}
		if _, err := Write(in); err == nil {
			t.Fatalf("host %q accepted", h)
		}
	}
	in = input()
	in.Name = "Bad Name"
	if _, err := Write(in); err == nil {
		t.Fatal("name accepted")
	}
}

// T-PROF-KEYS: every line of any profile is a comment, a section or one of the closed keys.
func TestClosedKeys(t *testing.T) {
	allowed := map[string]bool{"PrivateKey": true, "Address": true, "DNS": true, "PublicKey": true, "PresharedKey": true,
		"Endpoint": true, "AllowedIPs": true, "PersistentKeepalive": true}
	b, _ := Write(input())
	for _, line := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		k, _, ok := strings.Cut(line, " = ")
		if line != "" && line != "[Interface]" && line != "[Peer]" && !strings.HasPrefix(line, "# ") && (!ok || !allowed[k]) {
			t.Fatalf("line %q", line)
		}
	}
}

func TestParseHostPort(t *testing.T) {
	cases := map[string]Endpoint{"192.0.2.1": {"192.0.2.1", 51820}, "192.0.2.1:4500": {"192.0.2.1", 4500},
		"2001:db8::1": {"2001:db8::1", 51820}, "[2001:db8::1]": {"2001:db8::1", 51820}, "[2001:db8::1]:9": {"2001:db8::1", 9},
		"Box.Example": {"box.example", 51820}, "box.example:1": {"box.example", 1}}
	for in, want := range cases {
		if got, ok := ParseHostPort(in, 51820); !ok || got != want {
			t.Fatalf("%q: %v %v", in, got, ok)
		}
	}
	for _, bad := range []string{"", "a:0", "a:65536", "a:+1", "a:b:c", "-a", "[2001:db8::1%x]", "192.0.2.1:0", "a_b", "[192.0.2.1]"} {
		if _, ok := ParseHostPort(bad, 51820); ok {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func FuzzWrite(f *testing.F) {
	f.Add("phone", "box.example", uint16(51820))
	f.Fuzz(func(t *testing.T, name, host string, port uint16) {
		in := input()
		in.Name, in.Endpoint = name, Endpoint{Host: host, Port: port}
		b, err := Write(in)
		if err != nil {
			return
		}
		if n := strings.Count(string(b), "\n"); n != 12 || len(b) > MaxLen {
			t.Fatalf("%d lines:\n%s", n, b)
		}
	})
}
