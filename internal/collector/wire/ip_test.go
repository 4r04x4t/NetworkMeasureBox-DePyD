package wire

import (
	"net/netip"
	"strings"
	"testing"
)

// T-COL-01 (addresses): the package's own address reader against the standard library's.

// addressSamples are literals of every form of the grammar. They use the documentation ranges
// (RFC 5737, RFC 3849) wherever the form allows; valid forms that cannot lie in one (a leading
// "::" before other groups) are left to FuzzAddress, which reaches them from these seeds.
func addressSamples() []string {
	mapped := "::ffff:" // the IPv4-mapped prefix, joined below to a documentation address
	return []string{
		"192.0.2.7", "0.0.0.0", "192.0.2.255", "192.0.2.07", "256.0.2.1", "192.0.2", "192.0.2.4.5", "192.0.2.", ".192.0.2", "192..2.3", "192.0.2.4 ",
		"::", "::1", "2001:db8::", "2001:db8::1", "2001:DB8:0:0:0:0:0:1", "2001:db8:0:0:1:0:0:1", "2001:db8:3:4:5:6:7:8", "2001:db8:3:4:5:6:7::",
		"2001:db8:3:4:5:6:7:8:9", "2001:db8:3:4:5:6:7", "2001:db8::2::3", ":2001:db8::", "2001:db8:::2", "2001:db8::12345", "2001:db8::g",
		mapped + "192.0.2.1", "2001:db8:3:4:5:6:192.0.2.1", "2001:db8:3:4:5:6:7:192.0.2.1", "2001:db8:3:4:5:192.0.2.1", "2001:db8::192.0.2.33",
		mapped + "192.0.2.01", mapped + "192.0.2", "2001:db8::1%eth0", "2001:db8::1%", "", " ", ":", ":::", "1", "example.net", "0xc0000201",
		"192.0.2.4:80", "[::1]", "::1 ", "2001:db8:3:4:5:6:7:8::", "0:0:0:0:0:0:0:0", "2001:db8:1111:2222:3333:4444:5555:6666",
		"2001:0db8:0000:0000:0000:0000:0000:0001", "::0.0.0.0", "2001:db8::3:4:5:6:7:8", "2001:db8:c:d:e:f:192.0.2.4", "2001:db8::00001",
	}
}

func checkAddress(t testing.TB, s string) {
	t.Helper()
	got, ok := appendAddress([]byte("x"), []byte(s))
	ref, err := netip.ParseAddr(s)
	want := err == nil && ref.Zone() == ""
	if ok != want {
		t.Fatalf("address %q: accepted %v, netip.ParseAddr %v (%v)", s, ok, want, err)
	}
	if !ok {
		if string(got) != "x" {
			t.Fatalf("address %q: refused and wrote %q", s, got)
		}
		return
	}
	if string(got) != "x"+ref.String() {
		t.Fatalf("address %q: kept as %q, netip gives %q", s, got[1:], ref)
	}
	again, ok := appendAddress(nil, got[1:])
	if !ok || string(again) != string(got[1:]) || len(again) > 45 {
		t.Fatalf("address %q: its kept form %q does not read back as itself", s, got[1:])
	}
}

func TestAddresses(t *testing.T) {
	for _, s := range addressSamples() {
		checkAddress(t, s)
	}
	for _, c := range [][2]string{{"2001:DB8:0:0:0:0:0:1", "2001:db8::1"}, {"2001:db8:0:0:1:0:0:1", "2001:db8::1:0:0:1"},
		{"::ffff:" + "192.0.2.1", "::ffff:" + "192.0.2.1"}, {"0:0:0:0:0:0:0:0", "::"}, {"192.0.2.7", "192.0.2.7"},
		{"2001:db8:3:4:5:6:192.0.2.1", "2001:db8:3:4:5:6:c000:201"}, {"2001:0db8:0000:0000:0000:0000:0000:0001", "2001:db8::1"}} {
		if got, ok := appendAddress(nil, []byte(c[0])); !ok || string(got) != c[1] {
			t.Errorf("address %q kept as %q (%v), want %q", c[0], got, ok, c[1])
		}
	}
}

// The address may lie in the spare room of the buffer it is appended to (as the decoder calls
// it): it is read whole before the buffer is written.
func TestAddressInPlace(t *testing.T) {
	room := make([]byte, 0, 128)
	room = append(room, "ab"...)
	text := room[2 : 2+len("2001:DB8:0:0:0:0:0:1")]
	copy(text, "2001:DB8:0:0:0:0:0:1")
	out, ok := appendAddress(room, text)
	if !ok || string(out) != "ab2001:db8::1" {
		t.Fatalf("in place: %q %v", out, ok)
	}
}

// FuzzAddress: the address reader and netip.ParseAddr accept the same literals (zones aside)
// and keep them in the same form.
func FuzzAddress(f *testing.F) {
	for _, s := range addressSamples() {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if len(s) > 2*maxIPBytes || strings.Contains(s, "%") && len(s) > maxIPBytes {
			return
		}
		checkAddress(t, s)
	})
}
