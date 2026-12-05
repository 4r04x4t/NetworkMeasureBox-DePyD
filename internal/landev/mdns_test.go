//go:build !router

package landev

import (
	"encoding/binary"
	"fmt"
	"net/netip"
	"testing"
	"time"

	fake "nmb/internal/testbed/clock"
)

// answer is an mDNS response with one A record of name (labels plain) for addr and ttl.
func answer(qr bool, name string, addr [4]byte, ttl uint32) []byte {
	flags := byte(0)
	if qr {
		flags = 0x84
	}
	b := []byte{0, 0, flags, 0, 0, 0, 0, 1, 0, 0, 0, 0}
	start := len(b)
	for _, l := range splitLabels(name) {
		b = append(append(b, byte(len(l))), l...) // #nosec G115 -- small test values; a Linux uid fits uint32
	}
	if len(b) == start {
		b = append(b, 0xc0, 12) // a pointer to itself: a loop
	} else {
		b = append(b, 0)
	}
	b = append(b, 0, 1, 0x80, 1)
	b = binary.BigEndian.AppendUint32(b, ttl)
	return append(append(b, 0, 4), addr[:]...)
}

func splitLabels(s string) []string {
	var out []string
	cur := ""
	for i := 0; i < len(s); i++ {
		if s[i] == '.' {
			out, cur = append(out, cur), ""
			continue
		}
		cur += string(s[i])
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}

var src = netip.AddrFrom4([4]byte{192, 0, 2, 9})

// OPENS-1 item 4: a host's own .local A record is taken; a query, another address, a name that is
// not .local or has other characters, a compression loop and an IPv6 source give nothing.
func TestParseMDNS(t *testing.T) {
	if got := ParseMDNS(answer(true, "Printer-2.LOCAL", src.As4(), 120), src); len(got) != 1 || got[0].Name != "Printer-2" || got[0].TTL != 2*time.Minute {
		t.Fatalf("%+v", got)
	}
	if got := ParseMDNS(answer(true, "p.local", src.As4(), 1<<30), src); len(got) != 1 || got[0].TTL != maxMDNSTTL {
		t.Fatalf("ttl not bounded: %+v", got)
	}
	for name, b := range map[string][]byte{
		"query":         answer(false, "p.local", src.As4(), 120),
		"other address": answer(true, "p.local", [4]byte{192, 0, 2, 77}, 120),
		"not local":     answer(true, "p.example", src.As4(), 120),
		"bare local":    answer(true, "local", src.As4(), 120),
		"markup":        answer(true, "<b>.local", src.As4(), 120),
		"loop":          answer(true, "", src.As4(), 120),
		"short":         {0, 0, 0x84},
	} {
		if got := ParseMDNS(b, src); len(got) != 0 {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if got := ParseMDNS(answer(true, "p.local", src.As4(), 120), netip.MustParseAddr("2001:db8::1")); len(got) != 0 {
		t.Errorf("IPv6 source: %+v", got)
	}
}

// The cache keeps a name for its lifetime, drops it on a goodbye (TTL 0), never holds more than
// MaxMDNSNames, and a lease's name wins over an mDNS name.
func TestMDNSCache(t *testing.T) {
	clk := fake.New(time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC), nil)
	var c MDNSCache
	c.Put([]MDNSName{{Addr: src, Name: "p", TTL: time.Minute}}, clk.Mono())
	if c.Names(clk.Mono())[src] != "p" {
		t.Fatal("not kept")
	}
	clk.Advance(time.Minute)
	if len(c.Names(clk.Mono())) != 0 {
		t.Fatal("kept after its lifetime")
	}
	c.Put([]MDNSName{{Addr: src, Name: "p", TTL: time.Hour}}, clk.Mono())
	c.Put([]MDNSName{{Addr: src, TTL: 0}}, clk.Mono())
	if len(c.Names(clk.Mono())) != 0 {
		t.Fatal("goodbye ignored")
	}
	for i := range MaxMDNSNames + 50 {
		a := netip.AddrFrom4([4]byte{10, 0, byte(i >> 8), byte(i)})
		c.Put([]MDNSName{{Addr: a, Name: fmt.Sprint("h", i), TTL: time.Hour + time.Duration(i)*time.Second}}, clk.Mono())
	}
	if n := len(c.Names(clk.Mono())); n != MaxMDNSNames {
		t.Fatalf("%d names", n)
	}
	l := List{Devices: []Device{{IP: "10.0.0.1", Name: "lease", Source: "dhcp"}, {IP: "10.0.1.20"}}}
	l.AddNames(c.Names(clk.Mono()), "mdns")
	if l.Devices[0].Name != "lease" || l.Devices[1].Name != "h276" || l.Devices[1].Source != "mdns" {
		t.Fatalf("%+v", l.Devices)
	}
}

func FuzzParseMDNS(f *testing.F) {
	f.Add(answer(true, "p.local", src.As4(), 120))
	f.Add(answer(true, "", src.As4(), 120))
	f.Fuzz(func(t *testing.T, b []byte) {
		for _, n := range ParseMDNS(b, src) {
			if n.Addr != src || n.Name == "" || len(n.Name) > maxName || n.TTL > maxMDNSTTL || !hostChars(n.Name) {
				t.Fatalf("%+v", n)
			}
		}
	})
}
