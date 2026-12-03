//go:build !router

package wire

import (
	"testing"

	"github.com/miekg/dns"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

func query(name string, t uint16, edns bool) []byte {
	m := new(dns.Msg)
	m.SetQuestion(name, t)
	m.Id = 0x1234
	if edns {
		m.SetEdns0(4096, true)
	}
	b, err := m.Pack()
	if err != nil {
		panic(err)
	}
	return b
}

// T-N12-11: the reader's refusals in the brief's order.
func TestRead(t *testing.T) {
	ok := query("Ads.Example.com.", dns.TypeA, true)
	q, v := Read(ok)
	if v != OK || q.Name != "ads.example.com." || !q.EDNS || !q.DO || q.Size != 1232 {
		t.Fatalf("%v %+v", v, q)
	}
	mod := func(f func(b []byte) []byte) []byte { return f(append([]byte(nil), ok...)) }
	two := new(dns.Msg)
	two.Question = []dns.Question{{Name: "a.example.", Qtype: 1, Qclass: 1}, {Name: "b.example.", Qtype: 1, Qclass: 1}}
	twoB, _ := two.Pack()
	for name, c := range map[string]struct {
		raw   []byte
		v     Verdict
		rcode int
	}{
		"short":     {ok[:16], Drop, 0},
		"answer":    {mod(func(b []byte) []byte { b[2] |= 0x80; return b }), Drop, 0},
		"two qs":    {twoB, Drop, 0},
		"opcode 5":  {mod(func(b []byte) []byte { b[2] |= 5 << 3; return b }), Answer, dns.RcodeNotImplemented},
		"pointer":   {append(append([]byte(nil), ok[:12]...), 0xc0, 0x0c, 0, 1, 0, 1), Drop, 0},
		"dot":       {append(append([]byte(nil), ok[:12]...), 3, 'a', '.', 'b', 0, 0, 1, 0, 1), Drop, 0},
		"space":     {append(append([]byte(nil), ok[:12]...), 3, 'a', ' ', 'b', 0, 0, 1, 0, 1), Drop, 0},
		"no type":   {append(append([]byte(nil), ok[:12]...), 1, 'a', 0, 0), Drop, 0},
		"class CH":  {query("version.bind.", dns.TypeTXT, false), Answer, dns.RcodeRefused},
		"two OPT":   {twoOPT(), Answer, dns.RcodeFormatError},
		"version 1": {version1(), Answer, dns.RcodeBadVers},
	} {
		if name == "class CH" {
			c.raw[len(c.raw)-1] = 3
		}
		q, v := Read(c.raw)
		if v != c.v || (v == Answer && q.Rcode != c.rcode) {
			t.Errorf("%s: %v %d", name, v, q.Rcode)
		}
	}
}

func twoOPT() []byte {
	m := new(dns.Msg)
	m.SetQuestion("example.com.", dns.TypeA)
	m.SetEdns0(1232, false)
	m.Extra = append(m.Extra, m.Extra[0])
	b, _ := m.Pack()
	return b
}

func version1() []byte {
	m := new(dns.Msg)
	m.SetQuestion("example.com.", dns.TypeA)
	o := m.SetEdns0(1232, false).IsEdns0()
	o.SetVersion(1)
	b, _ := m.Pack()
	return b
}

// T-N12-16: the sinkhole forms; RD echoed, RA set, AD clear; EDE 15 only with EDNS.
func TestSinkhole(t *testing.T) {
	for _, c := range []struct {
		t    uint16
		edns bool
		ans  string
	}{{dns.TypeA, false, "0.0.0.0"}, {dns.TypeAAAA, true, "::"}, {dns.TypeMX, false, ""}} {
		q, _ := Read(query("ads.example.com.", c.t, c.edns))
		checkSinkhole(t, Sinkhole(q, false), c.ans, c.edns)
	}
	q, _ := Read(query("ads.example.com.", dns.TypeA, false))
	if r := Sinkhole(q, true); r.Rcode != dns.RcodeNameError || !r.Authoritative || len(r.Answer) != 0 {
		t.Fatalf("nxdomain mode %v", r)
	}
}

func checkSinkhole(t *testing.T, r *dns.Msg, ans string, edns bool) {
	t.Helper()
	if r.Id != 0x1234 || !r.RecursionDesired || !r.RecursionAvailable || r.AuthenticatedData || r.Rcode != 0 {
		t.Fatalf("header %+v", r.MsgHdr)
	}
	switch {
	case ans == "" && len(r.Answer) != 0, ans != "" && (len(r.Answer) != 1 || r.Answer[0].Header().Ttl != 300):
		t.Fatalf("%v", r.Answer)
	}
	o := r.IsEdns0()
	if (o != nil) != edns || (o != nil && (len(o.Option) != 1 || o.Option[0].(*dns.EDNS0_EDE).InfoCode != EDEBlocked)) {
		t.Fatalf("OPT %v", o)
	}
}

// T-N12-33: special names and RFC 6303 zones are answered here; other types of a single label go on.
func TestSpecial(t *testing.T) {
	sr := SpecialRules{PlainNames: true}
	get := func(n string, ty uint16) (*dns.Msg, bool) { q, _ := Read(query(n, ty, false)); return Special(q, sr) }
	if r, ok := get("localhost.", dns.TypeA); !ok || r.Answer[0].(*dns.A).A.String() != "127.0.0.1" {
		t.Fatal("localhost")
	}
	if r, ok := get("printer.", dns.TypeA); !ok || r.Rcode != dns.RcodeNameError || r.Authoritative || len(r.Ns) != 0 {
		t.Fatal("A printer")
	}
	for _, ty := range []uint16{dns.TypeDS, dns.TypeSOA, dns.TypeNS, dns.TypeDNSKEY} {
		if _, ok := get("com.", ty); ok {
			t.Fatalf("type %d of com kept local", ty)
		}
	}
}

// RFC 6303 3: the empty zones at the apex and below; a zone switched off goes on.
func TestLocalZones(t *testing.T) {
	sr := SpecialRules{PlainNames: true}
	get := func(n string, ty uint16) (*dns.Msg, bool) { q, _ := Read(query(n, ty, false)); return Special(q, sr) }
	if r, ok := get("10.in-addr.arpa.", dns.TypeSOA); !ok || r.Answer[0].(*dns.SOA).Mbox != "nobody.invalid." || r.Answer[0].Header().Ttl != 10800 {
		t.Fatal("apex SOA")
	}
	if r, ok := get("10.in-addr.arpa.", dns.TypeA); !ok || r.Rcode != 0 || len(r.Answer) != 0 || len(r.Ns) != 1 {
		t.Fatal("apex NODATA")
	}
	if r, ok := get("4.3.2.10.in-addr.arpa.", dns.TypePTR); !ok || r.Rcode != dns.RcodeNameError || !r.Authoritative || len(r.Ns) != 1 {
		t.Fatal("below the apex")
	}
	q, _ := Read(query("4.3.2.10.in-addr.arpa.", dns.TypePTR, false))
	if _, ok := Special(q, SpecialRules{ZoneOff: map[string]bool{"10.in-addr.arpa.": true}}); ok {
		t.Fatal("a zone switched off was kept local")
	}
	if _, ok := get("x.20.172.in-addr.arpa.", dns.TypePTR); !ok {
		t.Fatal("172.20/16 not local")
	}
}

// N12-R3: without EDNS an answer is at most 512 bytes, cut with TC=1.
func TestPackSize(t *testing.T) {
	q, _ := Read(query("big.example.com.", dns.TypeTXT, false))
	r := Reply(q, 0, 0)
	for range 40 {
		r.Answer = append(r.Answer, &dns.TXT{Hdr: hdr("big.example.com.", dns.TypeTXT, 60), Txt: []string{"0123456789012345678901234567890123456789"}})
	}
	b, err := Pack(r, q, false)
	m := new(dns.Msg)
	if err != nil || len(b) > 512 || m.Unpack(b) != nil || !m.Truncated {
		t.Fatalf("%d %v", len(b), err)
	}
	if b, _ := Pack(r, q, true); len(b) <= 512 {
		t.Fatal("TCP answer cut")
	}
}

func FuzzQuery(f *testing.F) {
	f.Add(query("ads.example.com.", dns.TypeA, true))
	f.Add(twoOPT())
	f.Fuzz(func(t *testing.T, raw []byte) {
		q, v := Read(raw)
		switch v {
		case OK:
			if b, err := Pack(Sinkhole(q, false), q, false); err == nil && len(b) > q.Size {
				t.Fatalf("answer %d > %d", len(b), q.Size)
			}
			Special(q, SpecialRules{PlainNames: true})
		case Answer:
			_, _ = Pack(Reply(q, q.Rcode, 0), q, false)
		}
	})
}
