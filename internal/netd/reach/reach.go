// Package reach is the guest receiver's probes (package GAPS-6 item 1): echo round trips
// pinned to one link and the isolation check between the guest Wi-Fi and the wired LAN. A probe
// never leaves the link it names (SO_BINDTODEVICE), so a reply proves that path.
package reach

import (
	"context"
	"net/netip"
	"strconv"
	"time"
)

// Echo is one target's echo result. Times are milliseconds; Got 0 means no reply (no time is
// shown then, never a zero).
type Echo struct {
	Link   string  `json:"link"`
	Target string  `json:"target"`
	Sent   int     `json:"sent"`
	Got    int     `json:"got"`
	MinMs  float64 `json:"min_ms,omitempty"`
	AvgMs  float64 `json:"avg_ms,omitempty"`
	MaxMs  float64 `json:"max_ms,omitempty"`
	Reason string  `json:"reason,omitempty"` // no_target, socket, send
}

// Pinger sends count echo requests to dst on link and collects the round trips (a fake in
// tests). Each reply waits at most wait.
type Pinger func(ctx context.Context, link string, dst netip.Addr, count int, wait time.Duration) Echo

// Dialer tries a TCP connect to dst:port on link; true: the connect completed.
type Dialer func(ctx context.Context, link string, dst netip.AddrPort, wait time.Duration) bool

// The isolation verdicts (Isolation.Verdict).
const (
	VerdictIsolated   = "isolated"    // nothing of the LAN answered from the guest link
	VerdictReachable  = "reachable"   // a LAN host answered through the guest link
	VerdictRouterOnly = "router_only" // only the LAN gateway's address answered (often the same router)
	VerdictShared     = "shared"      // both links are on one subnet: no isolation at all
	VerdictNotChecked = "not_checked" // a link or its subnet is missing
	isoPorts          = "53,80,443"   // the gateway's usual ports, for the record
	isoWait           = 2 * time.Second
)

// Isolation is the answer to "can the guest Wi-Fi reach the LAN?".
type Isolation struct {
	Verdict     string `json:"verdict"`
	GuestSubnet string `json:"guest_subnet,omitempty"`
	LANSubnet   string `json:"lan_subnet,omitempty"`
	Target      string `json:"target,omitempty"`   // the LAN address tried from the guest link
	Answered    string `json:"answered,omitempty"` // icmp or tcp:<port> that answered
	Ports       string `json:"ports,omitempty"`
}

// Side is one link's addresses as the probe sees them.
type Side struct {
	Link    string
	Subnet  netip.Prefix // the link's IPv4 subnet (masked)
	Gateway netip.Addr   // its default route's gateway; invalid: none
	Hosts   []netip.Addr // other hosts seen on the link (the isolation check tries up to 3)
}

// Report is one probe round: the round trips on both links and the isolation verdict.
type Report struct {
	At        int64     `json:"ts"`
	Guest     Echo      `json:"guest"`
	LAN       Echo      `json:"lan"`
	Isolation Isolation `json:"isolation"`
}

// Probe runs one round: count echoes to each link's gateway on that link, then the isolation
// check from the guest link towards the LAN's gateway.
func Probe(ctx context.Context, guest, lan Side, ping Pinger, dial Dialer, count int, now func() time.Time) Report {
	r := Report{At: now().Unix()}
	r.Guest = echoOf(ctx, guest, ping, count)
	r.LAN = echoOf(ctx, lan, ping, count)
	r.Isolation = Isolate(ctx, guest, lan, ping, dial)
	return r
}

func echoOf(ctx context.Context, s Side, ping Pinger, count int) Echo {
	if s.Link == "" || !s.Gateway.IsValid() {
		return Echo{Link: s.Link, Reason: "no_target"}
	}
	return ping(ctx, s.Link, s.Gateway, count, time.Second)
}

// Isolate checks whether the LAN answers from the guest link: the LAN's gateway and up to three
// other LAN hosts the box has seen, each by an echo and then a TCP connect to the usual ports.
// One subnet on both links is "shared" without a probe. Only the gateway answering is
// "router_only": a home router that serves both networks often answers on its LAN address.
func Isolate(ctx context.Context, guest, lan Side, ping Pinger, dial Dialer) Isolation {
	iso := Isolation{Verdict: VerdictNotChecked, Ports: isoPorts}
	if guest.Subnet.IsValid() {
		iso.GuestSubnet = guest.Subnet.String()
	}
	if lan.Subnet.IsValid() {
		iso.LANSubnet = lan.Subnet.String()
	}
	if guest.Link == "" || lan.Link == "" || !guest.Subnet.IsValid() || !lan.Subnet.IsValid() {
		return iso
	}
	if guest.Subnet.Overlaps(lan.Subnet) {
		iso.Verdict = VerdictShared
		return iso
	}
	gw := lan.Gateway
	if !gw.IsValid() {
		gw = lan.Subnet.Addr().Next() // the usual router address of the LAN
	}
	iso.Verdict = VerdictIsolated
	for _, h := range targets(gw, lan) {
		how := answers(ctx, guest.Link, h, ping, dial)
		if how == "" {
			continue
		}
		if h != gw {
			iso.Verdict, iso.Target, iso.Answered = VerdictReachable, h.String(), how
			return iso
		}
		iso.Verdict, iso.Target, iso.Answered = VerdictRouterOnly, h.String(), how
	}
	if iso.Target == "" {
		iso.Target = gw.String()
	}
	return iso
}

// targets: the gateway first, then up to three other IPv4 hosts of the LAN's subnet.
func targets(gw netip.Addr, lan Side) []netip.Addr {
	out := []netip.Addr{gw}
	for _, h := range lan.Hosts {
		if len(out) == 4 {
			break
		}
		if h.Is4() && h != gw && lan.Subnet.Contains(h) {
			out = append(out, h)
		}
	}
	return out
}

// answers says how h answered from link ("icmp", "tcp:<port>") or "" when it did not.
func answers(ctx context.Context, link string, h netip.Addr, ping Pinger, dial Dialer) string {
	if e := ping(ctx, link, h, 2, isoWait); e.Got > 0 {
		return "icmp"
	}
	for _, port := range []uint16{53, 80, 443} {
		if dial(ctx, link, netip.AddrPortFrom(h, port), isoWait) {
			return "tcp:" + strconv.Itoa(int(port))
		}
	}
	return ""
}
