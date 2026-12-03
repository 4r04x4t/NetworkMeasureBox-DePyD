package register

import (
	"bytes"
	"errors"
	"net/netip"
	"strings"
	"testing"

	"nmb/internal/testbed/host"
	"nmb/internal/wg/wgkey"
)

func TestMain(m *testing.M) { host.Main(m) }

// The VPN ranges must be private (F-04a: cidr4 private, cidr6 ULA), so the documentation blocks
// of internal/testbed/reserved cannot stand in for them: the tests build the F-04a defaults
// (10.8.0.0/24, fd42:42:42::/64) and a few other private ranges from bytes. Nothing is dialled.
func a4(b ...byte) netip.Addr { return netip.AddrFrom4([4]byte(b)) }

func a6(id byte) netip.Addr {
	return netip.AddrFrom16([16]byte{0xfd, 0x42, 0, 0x42, 0, 0x42, 15: id})
}

func vpn4(last byte) netip.Addr { return a4(10, 8, 0, last) }

func peer(name string, v4, v6 netip.Addr, b byte) Peer {
	var k, psk wgkey.Key
	k[0], psk[0] = b, b+1
	return Peer{Name: name, IPv4: v4, IPv6: v6, PublicKey: k, PSK: psk, Created: 1, State: StateActive}
}

// T-REG-1..4: round trip; a broken file is invalid, never an empty list.
func TestParse(t *testing.T) {
	in := []Peer{peer("a", vpn4(2), a6(2), 1), peer("b", vpn4(3), netip.Addr{}, 5)}
	b, err := Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "private") {
		t.Fatal("a private key field in the register")
	}
	out, err := Parse(b)
	if err != nil || len(out) != 2 || out[0] != in[0] || out[1] != in[1] {
		t.Fatalf("%v %+v", err, out)
	}
	q := func(a netip.Addr) []byte { return []byte(`"` + a.String() + `"`) }
	bad := [][]byte{nil, []byte("{"), []byte(`{"format":"x","peers":[]}`), bytes.Repeat([]byte(" "), MaxFile+1),
		bytes.Replace(b, []byte(`"b"`), []byte(`"a"`), 1), bytes.Replace(b, q(vpn4(3)), q(vpn4(2)), 1),
		bytes.Replace(b, []byte(`"active"`), []byte(`"gone"`), 1), bytes.Replace(b, q(vpn4(3)), q(a6(1)), 1),
		append(b, []byte("{}")...)}
	for i, x := range bad {
		if _, err := Parse(x); !errors.Is(err, ErrInvalid) {
			t.Fatalf("case %d accepted", i)
		}
	}
	if out, err := Parse([]byte(`{"format":"nmb-wg-peers/1","peers":[],"extra":1}`)); err != nil || len(out) != 0 {
		t.Fatal("unknown keys are ignored")
	}
}

// T-ALLOC-1..4: lowest free; the IPv6 id from the IPv4 digits with its collision fallback.
func TestAlloc(t *testing.T) {
	s4, s6 := netip.PrefixFrom(vpn4(1), 24), netip.PrefixFrom(a6(1), 64)
	if a, _ := Next4(s4, nil); a != vpn4(2) {
		t.Fatal(a)
	}
	peers := []Peer{peer("a", vpn4(2), a6(2), 1), peer("b", vpn4(4), a6(0x12), 3)}
	if a, _ := Next4(s4, peers); a != vpn4(3) {
		t.Fatal(a)
	}
	if v6, _ := Next6(s6, s4, vpn4(12), peers); v6 != a6(3) {
		t.Fatalf("collision fallback %v", v6) // the ids 0x12 and 2 are taken
	}
	if v6, _ := Next6(s6, s4, vpn4(7), peers); v6 != a6(7) {
		t.Fatal(v6)
	}
}

// T-ALLOC-5..6: a /30 holds one peer; a /16's network, broadcast and server addresses are not
// usable; an id that does not fit a /120 falls back to the lowest free one.
func TestAllocBounds(t *testing.T) {
	s30 := netip.PrefixFrom(a4(10, 9, 0, 1), 30)
	if a, _ := Next4(s30, nil); a != a4(10, 9, 0, 2) {
		t.Fatal(a)
	}
	if _, err := Next4(s30, []Peer{peer("a", a4(10, 9, 0, 2), netip.Addr{}, 1)}); err != ErrFull {
		t.Fatal("a /30 has one peer address")
	}
	s16 := netip.PrefixFrom(a4(10, 10, 0, 1), 16)
	for _, x := range []netip.Addr{a4(10, 10, 0, 0), a4(10, 10, 0, 1), a4(10, 10, 255, 255), a4(10, 11, 0, 1)} {
		if Usable4(s16, x) {
			t.Fatalf("%s usable", x)
		}
	}
	if !Usable4(s16, a4(10, 10, 1, 0)) {
		t.Fatal("x.x.1.0 is a host of a /16")
	}
	s120 := netip.PrefixFrom(a6(1), 120)
	if v6, _ := Next6(s120, s16, a4(10, 10, 1, 2), nil); v6 != a6(2) {
		t.Fatal(v6) // host 258 does not fit 8 bits: the lowest free id
	}
}

func FuzzParse(f *testing.F) {
	b, _ := Marshal([]Peer{peer("a", vpn4(2), a6(2), 1)})
	f.Add(b)
	f.Fuzz(func(t *testing.T, in []byte) {
		out, err := Parse(in)
		if err != nil {
			return
		}
		again, err := Marshal(out)
		if err != nil {
			t.Fatal(err)
		}
		if back, err := Parse(again); err != nil || len(back) != len(out) {
			t.Fatal("no round trip")
		}
	})
}
