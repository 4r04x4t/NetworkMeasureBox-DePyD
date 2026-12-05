//go:build !router

package netdsvc

import (
	"bufio"
	"context"
	"encoding/json"
	"net/netip"
	"os"
	"slices"
	"time"

	"nmb/internal/clock"
	"nmb/internal/landev"
	"nmb/platform/linux/rtnl"
)

// The LAN device verbs (package G2): lan.devices reads the list; lan.scan starts a bounded
// sweep of the LAN's own subnets; lan.scan_stop ends it. Owner-only in nmbd.
const (
	OpLANDevices  = "lan.devices"
	OpLANScan     = "lan.scan"
	OpLANScanStop = "lan.scan_stop"
	scanGap       = 20 * time.Millisecond // 50 probes a second at most
	lanFileMax    = 4096
)

// neighReader is the kernel side of the list (rtnl.Backend; a fake in tests).
type neighReader interface {
	Links(ctx context.Context) ([]rtnl.Link, error)
	Addrs(ctx context.Context, family uint8) ([]rtnl.Addr, error)
	Neighbours(ctx context.Context, family uint8) ([]rtnl.Neigh, error)
}

// LANDevices answers the verbs over the kernel, netd's status and the published LAN file.
type LANDevices struct {
	K       neighReader
	Status  func() Status
	LANFile string
	OUI     *landev.OUI
	Scanner *landev.Scanner
	// MDNS are the names the LAN's hosts announced (mdns.go); nil: none. Now is its clock.
	MDNS *landev.MDNSCache
	Now  func() clock.Mono
	// Extra is one more link to explore (the guest receiver's while it holds a lease); nil: none.
	Extra func() string
}

// NewLANDevices wires the verbs on the real kernel and clock.
func NewLANDevices(k neighReader, status func() Status, clk clock.Clock) *LANDevices {
	return &LANDevices{K: k, Status: status, LANFile: LANFile, OUI: landev.NewOUI(nil), MDNS: &landev.MDNSCache{}, Now: clk.Mono,
		Scanner: &landev.Scanner{Probe: landev.UDPProbe, Now: func() int64 { return clk.Wall().Unix() },
			Pace: func(ctx context.Context) error { return clk.Sleep(ctx, scanGap) }}}
}

// Call runs one verb.
func (l *LANDevices) Call(ctx context.Context, op string) landev.List {
	sc, err := l.scope(ctx)
	switch {
	case err != nil:
		return landev.List{State: landev.StateFailed, Scan: l.Scanner.Status()}
	case len(sc.Links) == 0:
		return landev.List{State: landev.StateNoLAN, Scan: l.Scanner.Status()}
	}
	switch op {
	case OpLANScan:
		if ts, nets, err := landev.Targets(sc); err == nil {
			_ = l.Scanner.Start(context.Background(), ts, nets) // busy: the running scan is shown
		} else {
			out := l.list(ctx, sc)
			out.Scan.State = landev.ScanNoSubnet
			return out
		}
	case OpLANScanStop:
		l.Scanner.Stop()
	}
	return l.list(ctx, sc)
}

func (l *LANDevices) list(ctx context.Context, sc landev.Scope) landev.List {
	ns, err := l.K.Neighbours(ctx, 0)
	if err != nil {
		return landev.List{State: landev.StateFailed, Scan: l.Scanner.Status()}
	}
	out := landev.Build(sc, ns, l.leaseNames(), l.OUI)
	if l.MDNS != nil {
		out.AddNames(l.MDNS.Names(l.Now()), "mdns") // a lease's name comes first
	}
	out.Scan = l.Scanner.Status()
	return out
}

func (l *LANDevices) leaseNames() map[netip.Addr]string {
	m := map[netip.Addr]string{}
	if st := l.Status(); st.DHCP != nil {
		for _, v := range st.DHCP.List {
			if a, err := netip.ParseAddr(v.IP); err == nil && v.Host != "" {
				m[a] = v.Host
			}
		}
	}
	return m
}

// scope is the LAN: router mode's served segments (the published file), else the measuring link.
func (l *LANDevices) scope(ctx context.Context) (landev.Scope, error) {
	links, err := l.K.Links(ctx)
	if err != nil {
		return landev.Scope{}, err
	}
	want := l.lanLinks()
	sc := landev.Scope{Links: map[int32]string{}}
	for _, k := range links {
		if want[k.Name] {
			sc.Links[k.Index] = k.Name
		}
	}
	if len(sc.Links) == 0 {
		return sc, nil
	}
	addrs, err := l.K.Addrs(ctx, afInet)
	if err != nil {
		return landev.Scope{}, err
	}
	for _, a := range addrs {
		if _, ok := sc.Links[a.Link]; ok {
			sc.Subnets = append(sc.Subnets, a.Prefix)
		}
	}
	return sc, nil
}

// afInet is AF_INET.
const afInet = 2

func (l *LANDevices) lanLinks() map[string]bool {
	out := l.servedLinks()
	if len(out) == 0 {
		if m := l.Status().Measuring.Link; m != "" {
			out[m] = true
		}
	}
	if l.Extra != nil {
		if x := l.Extra(); x != "" {
			out[x] = true
		}
	}
	return out
}

// ServedLinks are router mode's served LAN links (the published file), sorted; none outside it.
func (l *LANDevices) ServedLinks() []string {
	var out []string
	for k := range l.servedLinks() {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func (l *LANDevices) servedLinks() map[string]bool {
	out := map[string]bool{}
	if f, err := os.Open(l.LANFile); err == nil {
		var doc struct {
			Link     string `json:"link"`
			Segments []struct {
				Link string `json:"link"`
			} `json:"segments"`
		}
		b, _ := bufio.NewReaderSize(f, lanFileMax).Peek(lanFileMax)
		_ = f.Close()
		if json.Unmarshal(b, &doc) == nil && doc.Link != "" {
			out[doc.Link] = true
			for _, s := range doc.Segments {
				out[s.Link] = true
			}
		}
	}
	return out
}

// CallLAN asks netd for the device list or runs a scan verb.
func CallLAN(ctx context.Context, dial Dial, clk clock.Clock, op string) (landev.List, error) {
	req, _ := json.Marshal(struct {
		Op string `json:"op"`
	}{op})
	var st landev.List
	if err := exchange(ctx, dial, clk, ioBound, req, &st); err != nil {
		return landev.List{}, err
	}
	if st.State == "" {
		return landev.List{}, ErrRefused
	}
	return st, nil
}

// lanVerb answers one lan.* request line.
func (s *Server) lanVerb(line []byte) []byte {
	op := opOf(line)
	if s.LAN == nil || (op != OpLANDevices && op != OpLANScan && op != OpLANScanStop) {
		return []byte(`{"refused":"bad_request"}`)
	}
	ctx, cancel := s.Clock.WithTimeout(context.Background(), ioBound)
	defer cancel()
	b, _ := json.Marshal(s.LAN(ctx, op)) // plain types
	return b
}
