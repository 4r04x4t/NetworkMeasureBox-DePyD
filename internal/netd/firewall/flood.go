package firewall

import (
	"golang.org/x/sys/unix"

	"nmb/platform/linux/nft"
)

// Flood protection (package SEC-FLOOD). Its own table, nmb_flood, hooked before NMB's other
// input tables and before the host's usual filter priority, with policy accept: it only drops
// what is over a bound, so it never opens anything and never closes a normal service. Every
// rule is counted (no per-packet log); the counters feed the status and the network page.
//
// Router mode (flood_protect, default on), on every uplink:
//   - ct state invalid is dropped first;
//   - ICMP and ICMPv6 echo requests over EchoRate are dropped, before the conntrack accept
//     (one echo id counts as established after its first reply); PMTU (ICMP 3, ICMPv6 2),
//     neighbour discovery and router adverts are not touched;
//   - new TCP SYNs over SynPerSource per source address (a meter per family) and over SynTotal
//     in all are dropped;
//   - in the forward hook, a forwarded port's new connections over ConnsPerSource per source.
//
// Closed ports stay a silent drop: nmb_host's final drop, counted as "closed" in router mode.
//
// Standalone mode (host_filter, default off): the same SYN meter and a per-source connection
// count, only for the box's own TCP services (web, iperf3) and a new-packet meter for the
// WireGuard port; nothing else of the host's traffic is looked at.

// TableFlood is the flood table.
const TableFlood = "nmb_flood"

// Counter names (status keys and the page's labels).
const (
	CountInvalid = "invalid"
	CountEcho    = "echo"
	CountSynSrc  = "syn_source"
	CountSynAll  = "syn_total"
	CountFwdConn = "forward_conns"
	CountClosed  = "closed"
	CountSvcConn = "service_conns"
	CountWG      = "wireguard"
)

// FloodConfig are the bounds (firewall.* keys).
type FloodConfig struct {
	Router         bool   `json:"flood_protect"`            // router mode's WAN protections
	HostFilter     bool   `json:"host_filter"`              // standalone mode's filter for the box's own services
	SynPerSource   uint32 `json:"syn_per_source"`           // new TCP connections per second from one address
	SynTotal       uint32 `json:"syn_total"`                // new TCP connections per second in all
	EchoRate       uint32 `json:"echo_per_second"`          // echo requests per second in all
	ConnsPerSource uint32 `json:"forward_conns_per_source"` // open connections of one address
	WGPort         uint16 `json:"-"`                        // the WireGuard port (0: none)
}

// DefaultFlood are the defaults: generous for a home line, far below a flood.
func DefaultFlood() FloodConfig {
	return FloodConfig{Router: true, SynPerSource: 100, SynTotal: 2000, EchoRate: 10, ConnsPerSource: 300}
}

// Sets of the flood table.
const (
	setSyn4  = "syn4"
	setSyn6  = "syn6"
	setConn4 = "conn4"
	setConn6 = "conn6"
	setWG4   = "wg4"
	setWG6   = "wg6"
	// meterTimeout: a quiet source leaves its meter after a minute.
	meterTimeout = 60
)

func burst(rate uint32) uint16 { return uint16(min(max(rate*2, 1), 65535)) } // #nosec G115 -- bounded

func counted(name, stmt string, ms ...nft.Match) nft.Rule {
	return nft.Rule{Match: ms, Stmt: stmt, Counter: name}
}

var (
	ctNew     = nft.Match{Kind: nft.CtState, U32: nft.StateNew}
	ctInvalid = nft.Match{Kind: nft.CtState, U32: nft.StateInvalid}
	synMatch  = nft.Match{Kind: nft.TCPSyn}
)

func meter(set string, fam uint8, rate uint32) nft.Match {
	return nft.Match{Kind: nft.MeterOver, Name: set, U8: fam, U32: rate, U16: burst(rate)}
}

func connOver(set string, fam uint8, n uint32) nft.Match {
	return nft.Match{Kind: nft.ConnOver, Name: set, U8: fam, U32: n}
}

// FloodModel is the flood table for the uplinks of links (router: the WAN and its session),
// or nil when neither protection is on or there is nothing to guard.
func FloodModel(links []Link, cfg FloodConfig, router bool) *nft.Table {
	cfg = withDefaults(cfg)
	var ups []string
	for _, l := range links {
		if untrusted(l.Role) && nft.ValidName(l.Name) {
			ups = append(ups, l.Name)
		}
	}
	switch {
	case router && cfg.Router && len(ups) > 0:
		return routerFlood(ups, cfg)
	case !router && cfg.HostFilter:
		return hostFlood(cfg)
	}
	return nil
}

func withDefaults(c FloodConfig) FloodConfig {
	d := DefaultFlood()
	if c.SynPerSource == 0 {
		c.SynPerSource = d.SynPerSource
	}
	if c.SynTotal == 0 {
		c.SynTotal = d.SynTotal
	}
	if c.EchoRate == 0 {
		c.EchoRate = d.EchoRate
	}
	if c.ConnsPerSource == 0 {
		c.ConnsPerSource = d.ConnsPerSource
	}
	return c
}

func floodSets(conn bool) []nft.Set {
	s := []nft.Set{{Name: setSyn4, Timeout: meterTimeout}, {Name: setSyn6, V6: true, Timeout: meterTimeout}}
	if conn {
		s = append(s, nft.Set{Name: setConn4}, nft.Set{Name: setConn6, V6: true})
	}
	return s
}

func routerFlood(ups []string, cfg FloodConfig) *nft.Table {
	var in, fwd []nft.Rule
	for _, up := range ups {
		i := iif(up)
		in = append(in,
			counted(CountInvalid, nft.Drop, i, ctInvalid),
			counted(CountEcho, nft.Drop, i, nft.Match{Kind: nft.ICMPType, U8: 8}, nft.Match{Kind: nft.LimitOver, U32: cfg.EchoRate, U16: burst(cfg.EchoRate)}),
			counted(CountEcho, nft.Drop, i, nft.Match{Kind: nft.ICMPv6Type, U8: 128}, nft.Match{Kind: nft.LimitOver, U32: cfg.EchoRate, U16: burst(cfg.EchoRate)}),
			counted(CountSynSrc, nft.Drop, i, synMatch, ctNew, meter(setSyn4, 4, cfg.SynPerSource)),
			counted(CountSynSrc, nft.Drop, i, synMatch, ctNew, meter(setSyn6, 6, cfg.SynPerSource)),
			counted(CountSynAll, nft.Drop, i, synMatch, ctNew, nft.Match{Kind: nft.LimitOver, U32: cfg.SynTotal, U16: burst(cfg.SynTotal)}))
		dnat := nft.Match{Kind: nft.CtStatus, U32: nft.StatusDNAT}
		fwd = append(fwd,
			counted(CountInvalid, nft.Drop, i, ctInvalid),
			counted(CountFwdConn, nft.Drop, i, dnat, ctNew, connOver(setConn4, 4, cfg.ConnsPerSource)),
			counted(CountFwdConn, nft.Drop, i, dnat, ctNew, connOver(setConn6, 6, cfg.ConnsPerSource)))
	}
	return &nft.Table{Name: TableFlood, Comment: comment, Sets: floodSets(true), Chains: []nft.Chain{
		{Name: "input", Type: nft.TypeFilter, Hook: nft.HookInput, Priority: nft.PrioFilter - 10, Rules: in},
		{Name: "forward", Type: nft.TypeFilter, Hook: nft.HookForward, Priority: nft.PrioFilter - 10, Rules: fwd}}}
}

// hostFlood guards only the box's own services; it is placed after the host's filter
// (priority filter + 10): what the host drops never reaches it, what it accepts still can be cut.
func hostFlood(cfg FloodConfig) *nft.Table {
	var in []nft.Rule
	fams := []struct {
		fam       uint8
		syn, conn string
	}{{4, setSyn4, setConn4}, {6, setSyn6, setConn6}}
	for _, p := range []uint16{PortWeb, PortIperf3} {
		for _, f := range fams {
			in = append(in,
				counted(CountSynSrc, nft.Drop, append(tcp(p), synMatch, ctNew, meter(f.syn, f.fam, cfg.SynPerSource))...),
				counted(CountSvcConn, nft.Drop, append(tcp(p), ctNew, connOver(f.conn, f.fam, cfg.ConnsPerSource))...))
		}
	}
	sets := floodSets(true)
	if cfg.WGPort != 0 {
		wg := func(m nft.Match) []nft.Match {
			return []nft.Match{{Kind: nft.L4Proto, U8: unix.IPPROTO_UDP}, {Kind: nft.DPort, U16: cfg.WGPort}, ctNew, m}
		}
		in = append(in,
			counted(CountWG, nft.Drop, wg(meter(setWG4, 4, cfg.SynPerSource))...),
			counted(CountWG, nft.Drop, wg(meter(setWG6, 6, cfg.SynPerSource))...))
		sets = append(sets, nft.Set{Name: setWG4, Timeout: meterTimeout}, nft.Set{Name: setWG6, V6: true, Timeout: meterTimeout})
	}
	return &nft.Table{Name: TableFlood, Comment: comment, Sets: sets, Chains: []nft.Chain{
		{Name: "input", Type: nft.TypeFilter, Hook: nft.HookInput, Priority: nft.PrioFilter + 10, Rules: in}}}
}
