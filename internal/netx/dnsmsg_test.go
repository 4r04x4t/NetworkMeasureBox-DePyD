package netx

import (
	"encoding/binary"
	"net/netip"
	"testing"
)

// dnsReply builds a response to q with the given records (name as a pointer to the question).
func dnsReply(q []byte, rcode uint16, recs ...[]byte) []byte {
	m := append([]byte(nil), q...)
	binary.BigEndian.PutUint16(m[2:], dnsFlagQR|dnsFlagRD|rcode)
	binary.BigEndian.PutUint16(m[6:], uint16(len(recs))) // #nosec G115 -- test
	for _, r := range recs {
		m = append(m, r...)
	}
	return m
}

func rec(typ uint16, data []byte) []byte {
	r := binary.BigEndian.AppendUint16([]byte{0xc0, 12}, typ)
	r = append(r, 0, 1, 0, 0, 0, 60, 0, byte(len(data))) // #nosec G115 -- test data under 256
	return append(r, data...)
}

func TestDNSQueryAndAnswer(t *testing.T) {
	q, err := BuildQuery(0x1234, "fra.speedtest.clouvider.net.", TypeA)
	if err != nil {
		t.Fatal(err)
	}
	if want := 12 + 1 + 3 + 1 + 9 + 1 + 9 + 1 + 3 + 1 + 4; len(q) != want {
		t.Fatalf("query length %d, want %d", len(q), want)
	}
	m := dnsReply(q, 0, rec(5, []byte{3, 'c', 'd', 'n', 0}), rec(TypeA, []byte{192, 0, 2, 7}), rec(TypeAAAA, make([]byte, 16)))
	got, err := ParseAnswer(q, m, TypeA)
	if err != nil || len(got) != 1 || got[0] != netip.MustParseAddr("192.0.2.7") {
		t.Fatalf("got %v %v", got, err)
	}
}

func TestDNSRefusals(t *testing.T) {
	for _, h := range []string{"", "a..b", "bad host", "x/y", string(make([]byte, 300))} {
		if _, err := BuildQuery(1, h, TypeA); err == nil {
			t.Errorf("BuildQuery(%q) accepted", h)
		}
	}
	q, _ := BuildQuery(7, "example.org", TypeA)
	good := rec(TypeA, []byte{198, 51, 100, 1})
	cases := map[string][]byte{
		"short":     q[:5],
		"other id":  func() []byte { m := dnsReply(q, 0, good); m[1]++; return m }(),
		"not reply": func() []byte { m := dnsReply(q, 0, good); m[2] &^= 0x80; return m }(),
		"nxdomain":  dnsReply(q, 3, good),
		"truncated": func() []byte { m := dnsReply(q, 0, good); m[2] |= 0x02; return m }(),
		"other q":   func() []byte { m := dnsReply(q, 0, good); m[14] = 'z'; return m }(),
		"rdlen":     func() []byte { m := dnsReply(q, 0, good); return m[:len(m)-1] }(),
		"a len 16":  dnsReply(q, 0, rec(TypeA, make([]byte, 16))),
		"no answer": dnsReply(q, 0),
		"name loop": dnsReply(q, 0, append([]byte{63}, make([]byte, 20)...)),
	}
	for name, m := range cases {
		if got, err := ParseAnswer(q, m, TypeA); err == nil {
			t.Errorf("%s: accepted %v", name, got)
		}
	}
}

func TestDNSCap(t *testing.T) {
	q, _ := BuildQuery(9, "many.example", TypeAAAA)
	var recs [][]byte
	for range 40 {
		recs = append(recs, rec(TypeAAAA, netip.MustParseAddr("2001:db8::1").AsSlice()))
	}
	got, err := ParseAnswer(q, dnsReply(q, 0, recs...), TypeAAAA)
	if err != nil || len(got) != dnsMaxAddrs {
		t.Fatalf("got %d %v", len(got), err)
	}
}

func FuzzDNSAnswer(f *testing.F) {
	q, _ := BuildQuery(5, "a.example", TypeA)
	f.Add(dnsReply(q, 0, rec(TypeA, []byte{1, 2, 3, 4})))
	f.Fuzz(func(t *testing.T, m []byte) {
		got, err := ParseAnswer(q, m, TypeA)
		if err == nil && (len(got) == 0 || len(got) > dnsMaxAddrs) {
			t.Fatal(len(got))
		}
	})
}
