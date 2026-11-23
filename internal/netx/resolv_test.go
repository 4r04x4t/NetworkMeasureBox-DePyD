package netx

import (
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"
)

// SPD1-R11: the nameserver lines, at most three, IP literals without a zone, in file order;
// none is ErrNoNameserver (never Go's loopback fallback).
func TestParseResolvConf(t *testing.T) {
	linkLocal := netip.AddrFrom16([16]byte{0: 0xfe, 1: 0x80, 15: 1})
	mapped := netip.AddrFrom16(netip.MustParseAddr("198.51.100.1").As16())
	text := "# resolv.conf.auto\nsearch lan\nnameserver 192.0.2.53\n; c\nnameserver " + linkLocal.WithZone("eth0").String() +
		"\nnameserver bogus\nnameserver 2001:db8::53\nnameserver 0.0.0.0\nnameserver " + mapped.String() + "\nnameserver 198.51.100.2\n"
	got, err := ParseResolvConf([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"192.0.2.53:53", "[2001:db8::53]:53", "198.51.100.1:53"}
	if len(got) != len(want) {
		t.Fatalf("%v, want %v", got, want)
	}
	for i := range want {
		if got[i].String() != want[i] {
			t.Errorf("server %d: %s, want %s", i, got[i], want[i])
		}
	}
	for _, empty := range []string{"", "search lan\n", "nameserver\n", "nameserver " + linkLocal.WithZone("lo").String() + "\n", "#nameserver 192.0.2.1\n"} {
		if _, err := ParseResolvConf([]byte(empty)); !errors.Is(err, ErrNoNameserver) {
			t.Errorf("%q: %v", empty, err)
		}
	}
	dir := t.TempDir()
	if s, err := Nameservers(Sources{ResolvConf: writeFile(t, dir, "resolv.conf", "nameserver 192.0.2.9\n")}); err != nil || len(s) != 1 {
		t.Fatalf("Nameservers: %v %v", s, err)
	}
	if _, err := NewResolver(Dialer{}, nil); !errors.Is(err, ErrNoNameserver) {
		t.Fatalf("a resolver without servers: %v", err)
	}
}

func FuzzParseResolvConf(f *testing.F) {
	f.Add([]byte("nameserver 192.0.2.1\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		got, err := ParseResolvConf(data)
		if err == nil && (len(got) == 0 || len(got) > maxNameservers) {
			t.Fatalf("%d servers", len(got))
		}
		for _, ap := range got {
			if ap.Port() != dnsPort || ap.Addr().Zone() != "" {
				t.Fatalf("server %s", ap)
			}
		}
	})
}

// fakeDNS answers every A query with 192.0.2.80 and every other query with no answer, and
// counts what it saw.
func fakeDNS(t *testing.T) (netip.AddrPort, chan string) {
	t.Helper()
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	seen := make(chan string, 16)
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			if reply, name := answer(buf[:n]); reply != nil {
				seen <- name
				_, _ = pc.WriteTo(reply, from)
			}
		}
	}()
	return netip.MustParseAddrPort(pc.LocalAddr().String()), seen
}

// answer builds the reply to one query: the header with QR, RD, RA and one question copied, and
// for type A one answer pointing at the question's name.
func answer(q []byte) ([]byte, string) {
	if len(q) < 12 || binary.BigEndian.Uint16(q[4:]) != 1 {
		return nil, ""
	}
	end, name := 12, ""
	for end < len(q) && q[end] != 0 {
		l := int(q[end])
		if end+1+l > len(q) {
			return nil, ""
		}
		name += string(q[end+1:end+1+l]) + "."
		end += 1 + l
	}
	end += 5 // the root label, type, class
	if end > len(q) {
		return nil, ""
	}
	qtype := binary.BigEndian.Uint16(q[end-4:])
	out := append([]byte(nil), q[:end]...)
	binary.BigEndian.PutUint16(out[2:], 0x8180)
	binary.BigEndian.PutUint16(out[8:], 0)  // no authority
	binary.BigEndian.PutUint16(out[10:], 0) // no additional (the query's OPT is not echoed)
	if qtype != 1 {
		binary.BigEndian.PutUint16(out[6:], 0)
		return out, name
	}
	binary.BigEndian.PutUint16(out[6:], 1)
	out = append(out, 0xc0, 12, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4, 192, 0, 2, 80)
	return out, name
}

// SPD1-R11: a name is asked of the given server through the dialer (pinned to lo, the real
// SO_BINDTODEVICE); an IP literal is answered without a query.
func TestResolverLookup(t *testing.T) {
	srv, seen := fakeDNS(t)
	d, err := Pinned("lo")
	if err != nil {
		t.Fatal(err)
	}
	res, err := NewResolver(d, []netip.AddrPort{srv})
	if err != nil {
		t.Fatal(err)
	}
	addrs, err := res.Lookup(t.Context(), "ip4", "iperf.speed.test")
	if err != nil || len(addrs) != 1 || addrs[0] != netip.MustParseAddr("192.0.2.80") {
		t.Fatalf("lookup: %v %v", addrs, err)
	}
	if name := <-seen; name != "iperf.speed.test." {
		t.Fatalf("server saw %q", name)
	}
	lit, err := res.Lookup(t.Context(), "ip", "2001:db8::5")
	if err != nil || len(lit) != 1 || lit[0] != netip.MustParseAddr("2001:db8::5") {
		t.Fatalf("literal: %v %v", lit, err)
	}
	select {
	case name := <-seen:
		t.Fatalf("a literal was asked: %q", name)
	default:
	}
}

// SPD1-R11 (round 2, F9c): a dial that fails names the server it was meant for.
func TestResolverNamesItsServer(t *testing.T) {
	ap := netip.MustParseAddrPort("192.0.2.53:53")
	res, err := NewResolver(Dialer{Link: "bad link"}, []netip.AddrPort{ap})
	if err != nil {
		t.Fatal(err)
	}
	_, err = res.dial(t.Context(), "udp", "ignored")
	if err == nil || !strings.Contains(err.Error(), "192.0.2.53:53") {
		t.Fatalf("%v", err)
	}
}
