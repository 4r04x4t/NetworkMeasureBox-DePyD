package reach

import (
	"context"
	"net/netip"
	"testing"
	"time"
)

func fakes(answer map[netip.Addr]bool, tcp map[netip.AddrPort]bool) (Pinger, Dialer) {
	ping := func(_ context.Context, link string, dst netip.Addr, count int, _ time.Duration) Echo {
		e := Echo{Link: link, Target: dst.String(), Sent: count}
		if answer[dst] {
			e.Got, e.MinMs, e.AvgMs, e.MaxMs = count, 1, 2, 3
		}
		return e
	}
	dial := func(_ context.Context, _ string, dst netip.AddrPort, _ time.Duration) bool { return tcp[dst] }
	return ping, dial
}

var (
	gw    = netip.MustParseAddr("192.168.8.1")
	host  = netip.MustParseAddr("192.168.8.50")
	guest = Side{Link: "wlan0", Subnet: netip.MustParsePrefix("10.10.0.0/24"), Gateway: netip.MustParseAddr("10.10.0.1")}
	lan   = Side{Link: "eth0", Subnet: netip.MustParsePrefix("192.168.8.0/24"), Gateway: gw, Hosts: []netip.Addr{host}}
)

func TestIsolate(t *testing.T) {
	cases := []struct {
		name    string
		guest   Side
		ping    map[netip.Addr]bool
		tcp     map[netip.AddrPort]bool
		verdict string
		target  string
		how     string
	}{
		{"nothing answers", guest, nil, nil, VerdictIsolated, "192.168.8.1", ""},
		{"gateway only", guest, map[netip.Addr]bool{gw: true}, nil, VerdictRouterOnly, "192.168.8.1", "icmp"},
		{"lan host by tcp", guest, nil, map[netip.AddrPort]bool{netip.AddrPortFrom(host, 443): true}, VerdictReachable, "192.168.8.50", "tcp:443"},
		{"one subnet", Side{Link: "wlan0", Subnet: netip.MustParsePrefix("192.168.8.0/24")}, nil, nil, VerdictShared, "", ""},
		{"no guest address", Side{Link: "wlan0"}, nil, nil, VerdictNotChecked, "", ""},
	}
	for _, c := range cases {
		p, d := fakes(c.ping, c.tcp)
		iso := Isolate(context.Background(), c.guest, lan, p, d)
		if iso.Verdict != c.verdict || iso.Target != c.target || iso.Answered != c.how {
			t.Errorf("%s: got %+v", c.name, iso)
		}
	}
}

func TestTargetsBounded(t *testing.T) {
	l := lan
	l.Hosts = nil
	for i := 2; i < 20; i++ {
		l.Hosts = append(l.Hosts, netip.AddrFrom4([4]byte{192, 168, 8, byte(i)}))
	}
	l.Hosts = append(l.Hosts, netip.MustParseAddr("8.8.8.8"), gw)
	ts := targets(gw, l)
	if len(ts) != 4 || ts[0] != gw {
		t.Fatalf("targets %v", ts)
	}
	for _, x := range ts {
		if !l.Subnet.Contains(x) {
			t.Fatalf("outside the LAN: %v", x)
		}
	}
}

func TestProbeNoGateway(t *testing.T) {
	p, d := fakes(map[netip.Addr]bool{gw: true}, nil)
	r := Probe(context.Background(), Side{Link: "wlan0"}, lan, p, d, 3, func() time.Time { return time.Unix(5, 0) })
	if r.Guest.Reason != "no_target" || r.LAN.Got != 3 || r.At != 5 || r.Isolation.Verdict != VerdictNotChecked {
		t.Fatalf("%+v", r)
	}
}

func TestIsReplyAndChecksum(t *testing.T) {
	pkt := make([]byte, 28)
	pkt[0] = 0x45
	pkt[24], pkt[25], pkt[26], pkt[27] = 0, 7, 0, 3
	if !isReply(pkt, 7, 3) || isReply(pkt, 7, 4) || isReply(pkt[:10], 7, 3) {
		t.Fatal("isReply")
	}
	pkt[20] = 8 // a request is not a reply
	if isReply(pkt, 7, 3) {
		t.Fatal("request taken as reply")
	}
	msg := []byte{8, 0, 0, 0, 0, 1, 0, 1}
	c := checksum(msg)
	msg[2], msg[3] = byte(c>>8), byte(c&0xff) // #nosec G115 -- the two bytes of c
	if checksum(msg) != 0 {
		t.Fatal("checksum does not verify")
	}
}
