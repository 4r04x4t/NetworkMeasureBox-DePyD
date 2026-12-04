//go:build !router

package landev

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sort"
	"sync"

	"nmb/platform/linux/rtnl"
)

// Limits of the list and of the scan.
const (
	MaxDevices   = 256 // about 170 bytes each: the answer stays below netd's 64 KiB reply
	MaxScanHosts = 1024
	minScanBits  = 22 // a wider LAN subnet is not swept (at most 1022 hosts)
	maxName      = 63
)

// States of a list and of a scan (data; the GUI translates them).
const (
	StateOK      = "ok"
	StateFailed  = "failed"
	StateNoLAN   = "no_lan"
	ScanIdle     = "idle"
	ScanRunning  = "running"
	ScanDone     = "done"
	ScanStopped  = "stopped"
	ScanNoSubnet = "no_subnet"
)

// Device is one host the box has seen on a LAN link.
type Device struct {
	IP     string `json:"ip"`
	MAC    string `json:"mac"` // full; the route is owner-only
	Vendor string `json:"vendor,omitempty"`
	Name   string `json:"name,omitempty"`
	Source string `json:"name_source,omitempty"` // "dhcp", "mdns"
	Link   string `json:"link"`
	State  string `json:"state"` // reachable, stale, delay, probe, permanent
}

// Scan is the state of the last scan.
type Scan struct {
	State   string   `json:"state"`
	Subnets []string `json:"subnets,omitempty"`
	Probed  int      `json:"probed"`
	Started int64    `json:"started_ts,omitempty"`
}

// List is the answer of the device verb.
type List struct {
	State     string   `json:"state"`
	Devices   []Device `json:"devices,omitempty"`
	Truncated bool     `json:"truncated,omitempty"`
	Scan      Scan     `json:"scan"`
}

// Scope is the LAN: its links (by index, with names) and the IPv4 subnets a scan may touch,
// each with the box's own address on it.
type Scope struct {
	Links   map[int32]string
	Subnets []netip.Prefix // the box's own address with the subnet's length
}

// Build joins the neighbours of the LAN links with the lease names and the vendor table.
func Build(sc Scope, ns []rtnl.Neigh, names map[netip.Addr]string, oui *OUI) List {
	out := List{State: StateOK, Devices: []Device{}}
	for _, n := range ns {
		link, ok := sc.Links[n.Link]
		if !ok || !n.Seen() || !n.IP.IsValid() || n.IP.IsMulticast() {
			continue
		}
		if len(out.Devices) == MaxDevices {
			out.Truncated = true
			break
		}
		d := Device{IP: n.IP.String(), MAC: macString(n.MAC), Vendor: oui.Vendor(n.MAC), Link: link, State: stateName(n.State)}
		if h := names[n.IP]; h != "" {
			d.Name, d.Source = clip(h), "dhcp"
		}
		out.Devices = append(out.Devices, d)
	}
	sort.SliceStable(out.Devices, func(i, j int) bool {
		a, b := netip.MustParseAddr(out.Devices[i].IP), netip.MustParseAddr(out.Devices[j].IP)
		return a.Less(b)
	})
	return out
}

func macString(m [6]byte) string {
	return fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x", m[0], m[1], m[2], m[3], m[4], m[5])
}

func stateName(s uint16) string {
	switch {
	case s&rtnl.NudPermanent != 0:
		return "permanent"
	case s&rtnl.NudReachable != 0:
		return "reachable"
	case s&rtnl.NudDelay != 0:
		return "delay"
	case s&rtnl.NudProbe != 0:
		return "probe"
	}
	return "stale"
}

// clip keeps a printable name of at most maxName bytes.
func clip(s string) string {
	b := make([]byte, 0, min(len(s), maxName))
	for i := 0; i < len(s) && len(b) < maxName; i++ {
		if c := s[i]; c >= 0x20 && c < 0x7f {
			b = append(b, c)
		}
	}
	return string(b)
}

// Targets are the hosts of the scope's subnets, the box's own and the subnet's first and last
// address left out; a subnet wider than /22, an IPv6 one or a public one is refused.
func Targets(sc Scope) ([]netip.Addr, []string, error) {
	var out []netip.Addr
	var nets []string
	for _, p := range sc.Subnets {
		if !p.Addr().Is4() || !p.Addr().IsPrivate() || p.Bits() < minScanBits || p.Bits() > 30 {
			continue
		}
		own, base := p.Addr(), p.Masked()
		nets = append(nets, base.String())
		last := lastAddr(base)
		for a := base.Addr().Next(); a.IsValid() && a.Less(last); a = a.Next() {
			if a != own && len(out) < MaxScanHosts {
				out = append(out, a)
			}
		}
	}
	if len(out) == 0 {
		return nil, nil, errors.New("landev: no private IPv4 subnet of /22 or narrower on the LAN")
	}
	return out, nets, nil
}

func lastAddr(p netip.Prefix) netip.Addr {
	b := p.Addr().As4()
	host := uint32(1)<<(32-p.Bits()) - 1
	v := (uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])) | host
	return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
}

// Scanner runs one scan at a time: one probe per target, paced, so the kernel resolves each
// host's hardware address; it never leaves the targets it was given.
type Scanner struct {
	Probe func(ctx context.Context, to netip.Addr) error // one datagram; errors are expected (no host)
	Pace  func(ctx context.Context) error                // the gap between probes
	Now   func() int64

	mu     sync.Mutex
	st     Scan
	cancel context.CancelFunc
	done   chan struct{}
}

// ErrBusy is a scan request while one runs.
var ErrBusy = errors.New("landev: a scan runs")

// Start begins a scan of the targets in the background.
func (s *Scanner) Start(parent context.Context, targets []netip.Addr, nets []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.st.State == ScanRunning {
		return ErrBusy
	}
	ctx, cancel := context.WithCancel(parent)
	s.st, s.cancel, s.done = Scan{State: ScanRunning, Subnets: nets, Started: s.Now()}, cancel, make(chan struct{})
	go s.run(ctx, targets, s.done)
	return nil
}

func (s *Scanner) run(ctx context.Context, targets []netip.Addr, done chan struct{}) {
	defer close(done)
	end := ScanDone
	for _, a := range targets {
		if s.Pace(ctx) != nil {
			end = ScanStopped
			break
		}
		_ = s.Probe(ctx, a)
		s.mu.Lock()
		s.st.Probed++
		s.mu.Unlock()
	}
	s.mu.Lock()
	s.st.State = end
	s.cancel()
	s.mu.Unlock()
}

// Stop ends a running scan and waits for it.
func (s *Scanner) Stop() {
	s.mu.Lock()
	cancel, done := s.cancel, s.done
	s.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

// Status is the last scan's state.
func (s *Scanner) Status() Scan {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.st
	if st.State == "" {
		st.State = ScanIdle
	}
	st.Subnets = append([]string(nil), st.Subnets...)
	return st
}

// discardPort is the UDP port a probe goes to (RFC 863); the datagram only makes the kernel
// resolve the host's hardware address.
const discardPort = 9

// UDPProbe sends one byte to the discard port of a LAN host.
func UDPProbe(ctx context.Context, to netip.Addr) error {
	var d net.Dialer
	c, err := d.DialContext(ctx, "udp4", netip.AddrPortFrom(to, discardPort).String())
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	_, err = c.Write([]byte{0})
	return err
}
