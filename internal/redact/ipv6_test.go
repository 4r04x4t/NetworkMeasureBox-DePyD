package redact

import (
	"bytes"
	"math/rand/v2"
	"net/netip"
	"testing"
)

// The hand-written IPv6 and IPv4 parsers agree with net/netip (4.6: every textual form).
func FuzzAddrParsers(f *testing.F) {
	for _, s := range []string{"2001:db8::1", "::", "::ffff:" + "192.0.2.1", "2001:0DB8:0:0:0:0:0:1", "2001:db8:3:4:5:6:7::",
		"192.0.2.1", "1::2::3", "2001:db8::2:3:4:5:6:7", "01.2.3.4"} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		want, err := netip.ParseAddr(string(b))
		if bytes.ContainsAny(b, "%") {
			return
		}
		if got, ok := parseIPv6(b); want.Is6() && err == nil != ok || ok && netip.AddrFrom16(got) != want {
			t.Errorf("parseIPv6 %q: %v %v, netip %v %v", b, got, ok, want, err)
		}
		if got, ok := parseIPv4(b); ok && (err == nil && want != netip.AddrFrom4(got)) {
			t.Errorf("parseIPv4 %q: %v, netip %v", b, got, want)
		}
	})
}

// The automaton finds every occurrence of every pattern, overlapping ones included.
func TestAutomatonFindsAll(t *testing.T) {
	forms := [][]byte{[]byte("he"), []byte("she"), []byte("his"), []byte("hers"), []byte("e")}
	pats := make([]pattern, len(forms))
	for i, f := range forms {
		pats[i] = pattern{kind: KindSecret, length: len(f), key: i}
	}
	a := newAutomaton(forms, pats)
	text := []byte("ushershishe")
	got := map[[2]int]bool{}
	var s int32
	for i, c := range text {
		s = a.step(s, c)
		a.matches(s, func(p *pattern) { got[[2]int{i + 1 - p.length, p.key}] = true })
	}
	for k := range forms {
		for i := 0; i+len(forms[k]) <= len(text); i++ {
			if bytes.Equal(text[i:i+len(forms[k])], forms[k]) != got[[2]int{i, k}] {
				t.Errorf("pattern %q at %d: found %v", forms[k], i, got[[2]int{i, k}])
			}
		}
	}
}

// 5.12: the automaton at the limits of 4.11 (a generated needle set of about 128 KiB of needle
// bytes); its figures are recorded in the notes. The bound checked is the brief's 8 MiB.
func TestAutomatonSizeAtLimits(t *testing.T) {
	var forms [][]byte
	var pats []pattern
	rnd := rand.New(rand.NewPCG(5, 12)) // #nosec G404 -- a reproducible made-up needle set
	for total := 0; total+128 <= MaxNeedleBytes; total += 128 {
		f := make([]byte, 128)
		for i := range f {
			f[i] = byte(' ' + rnd.IntN(95)) // #nosec G115 -- a printable ASCII byte, 32 to 126
		}
		forms = append(forms, f)
		pats = append(pats, pattern{kind: KindSecret, length: len(f)})
	}
	a := newAutomaton(forms, pats)
	size := a.states()*4*4 + len(a.edgeB)*5 + len(a.root)*4
	t.Logf("automaton at the limits: %d needles, %d states, %d edges, about %d KiB", len(forms), a.states(), len(a.edgeB), size>>10)
	if size > 8<<20 {
		t.Errorf("automaton of %d bytes over 8 MiB", size)
	}
}

// An embedded IPv4 octet with a leading zero is refused, as net/netip refuses it (fuzz input
// "::00.0.0.0", testdata/fuzz/FuzzAddrParsers/58ecaacc2d61cf0a).
func TestParseIPv6RefusesLeadingZeroIPv4Octet(t *testing.T) {
	for _, s := range []string{"::00.0.0.0", "2001:db8::192.0.2.01", "2001:db8::0.010.0.1"} {
		if _, ok := parseIPv6([]byte(s)); ok {
			t.Errorf("parseIPv6 %q accepted; net/netip refuses an octet with a leading zero", s)
		}
	}
	for _, s := range []string{"::0.0.0.0", "2001:db8::192.0.2.10", "2001:db8::203.0.113.1"} {
		got, ok := parseIPv6([]byte(s))
		if want := netip.MustParseAddr(s); !ok || netip.AddrFrom16(got) != want {
			t.Errorf("parseIPv6 %q: %v %v, want %v", s, got, ok, want)
		}
	}
}
