package wire

// Adopted from the independent verifier's tests of S-13a (branch verify/S-13a at 92dff3f), split
// and cleaned for the gate. Addresses against the standard library, with the verifier's own
// generator. The fixed cases use the documentation ranges; the forms that cannot lie in one (a
// leading "::" before other groups) come from the generator, which builds them from pieces.

import (
	"net/netip"
	"strings"
	"testing"
)

// v6Piece is one group of a generated address text: hex digits, an IPv4 tail, or something odd.
func v6Piece(r *vRand) string {
	switch r.Intn(14) {
	case 0:
		return []string{"192.0.2.1", "192.0.2.4", "192.0.2.255", "0.0.0.0", "192.0.2", "192.0.2.4.5", "192.0.02.4", "256.0.2.1"}[r.Intn(8)]
	case 1:
		return "0"
	case 2:
		return []string{"", "12345", "g", "0000", "FFFF", "%eth0", " "}[r.Intn(7)]
	}
	var sb strings.Builder
	for n := 1 + r.Intn(4); n > 0; n-- {
		sb.WriteByte("0123456789abcdefABCDEF"[r.Intn(22)])
	}
	return sb.String()
}

// v6Random is a text of 1 to 10 groups with "::" at a random place or nowhere.
func v6Random(r *vRand) string {
	var sb strings.Builder
	groups := 1 + r.Intn(10)
	ell := -1
	if r.Intn(2) == 0 {
		ell = r.Intn(groups + 1)
	}
	for g := 0; g < groups; g++ {
		if g == ell {
			sb.WriteString("::")
		} else if g > 0 {
			sb.WriteByte(':')
		}
		sb.WriteString(v6Piece(r))
	}
	if ell == groups {
		sb.WriteString("::")
	}
	return sb.String()
}

// againstNetip: accepted exactly when netip accepts a literal without a zone, and kept in
// netip's form; a refused text writes nothing.
func againstNetip(t *testing.T, s string) {
	t.Helper()
	prefix := []byte("keep")
	out, ok := appendAddress(prefix, []byte(s))
	addr, err := netip.ParseAddr(s)
	want := err == nil && addr.Zone() == ""
	if ok != want {
		t.Fatalf("%q: accepted %v, netip %v (%v)", s, ok, want, err)
	}
	if ok && string(out[len(prefix):]) != addr.String() {
		t.Fatalf("%q: kept as %q, netip writes %q", s, out[len(prefix):], addr.String())
	}
	if !ok && string(out) != "keep" {
		t.Fatalf("%q: a refused address wrote %q", s, out)
	}
}

func TestVerifyAddressesAgainstNetip(t *testing.T) {
	tail := "192.0.2.4"
	fixed := []string{
		// an IPv4 tail where no room is left for it: seven groups before it, with and without "::"
		"2001:db8:3:4:5:6:7:" + tail, "2001:db8::3:4:5:6:7:" + tail, "2001:db8:3::4:5:6:7:" + tail, "2001:db8:3:4:5:6:7::" + tail,
		"2001:db8:3:4:5:6:7:8:" + tail, "2001:db8::" + tail + ":5", tail + "::", "2001:db8::" + tail + "::", "2001:db8:3:4:5:6:" + tail,
		"2001:db8:3:4:5:6:7:8::", "2001:db8:3:4::5:6:7:8", "2001:db8:3::4:5:6:7:8", ":", "::", ":::", "::::", "2001:", ":2001", "2001:db8::2::3",
		"2001:db8::3:4:5:6:" + tail, "2001:db8::3:4:5:" + tail, "0:0:0:0:0:0:0:" + tail, "0:0:0:0:0:0:0:0:" + tail, "2001:db8:3:4:5:6:7:8:9",
	}
	for _, s := range fixed {
		againstNetip(t, s)
	}
	const n = 50000 // the verifier ran 300,000
	r := newRand(5)
	for k := 0; k < n; k++ {
		if s := v6Random(r); s != "" && len(s) <= maxIPBytes {
			againstNetip(t, s)
		}
	}
}
