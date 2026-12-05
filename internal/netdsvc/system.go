//go:build !router

package netdsvc

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"
	obslog "nmb/internal/obs/log"
	"nmb/internal/obs/svclog"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/netd/dhcpc"
	"nmb/internal/netd/dhcpd"
	"nmb/internal/netd/firewall"
	"nmb/internal/netd/lan"
	"nmb/internal/netd/pppoe"
	wanplan "nmb/internal/netd/wan"
	"nmb/internal/ooklasvc"
	"nmb/netd/link"
	"nmb/netd/mode"
	"nmb/netd/uplink"
	"nmb/platform/linux/nft"
	"nmb/platform/linux/rtnl"
	"nmb/platform/linux/sockdiag"
	"nmb/platform/linux/tune"
)

// Files of the firewall: root's settings (read only) and netd's own state.
const (
	ConfFolder     = "/etc/nmb"
	OwnerLinksFile = "/var/lib/nmb-netd/owner_links.json"
	PendingFile    = "/var/lib/nmb-netd/pending.json"
	ModeFile       = "/var/lib/nmb-netd/mode.json"
	LeaseFile      = "/var/lib/nmb-netd/leases.json"
	APLeaseFile    = "/var/lib/nmb-netd/leases-ap.json" // the access point's DHCP service
	WANLeaseFile   = "/var/lib/nmb-netd/wan_lease.json"
	LANFile        = "/run/nmb-netd/lan.json"
	RunDir         = "/run/nmb-netd" // RuntimeDirectory: the socket, lan.json and the log level
)

const (
	passwdPath  = "/etc/passwd"
	meminfoPath = "/proc/meminfo"
	peerUser    = "nmbd"
	vpnUser     = "nmb-wg"
	iperf3User  = "nmb-iperf3"
	ipv6Conf    = "/proc/sys/net/ipv6/conf"
	readMax     = 1 << 20
)

// MemTotal is MemTotal of /proc/meminfo in bytes; 0 when it is not there.
func MemTotal(meminfo []byte) uint64 {
	for _, l := range bytes.Split(meminfo, []byte("\n")) {
		f := bytes.Fields(l)
		if len(f) == 3 && string(f[0]) == "MemTotal:" && string(f[2]) == "kB" {
			if kb, err := strconv.ParseUint(string(f[1]), 10, 40); err == nil {
				return kb << 10
			}
		}
	}
	return 0
}

func readSmall(p string) []byte {
	f, err := os.Open(p) // #nosec G304 -- fixed system paths
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	b, _ := io.ReadAll(io.LimitReader(f, readMax))
	return b
}

// ServeSystem is nmb-netd --serve: the watcher, the tuning, the loop and the status socket
// (mode 0666; SO_PEERCRED admits nmbd and root only) until SIGTERM or SIGINT.
func ServeSystem(stderr io.Writer) int {
	lg, lerr := svclog.Open(obslog.CompNetd(), svclog.Options{Out: stderr,
		Journal: svclog.OnJournal(os.Stderr), RunDir: RunDir, Trace: true})
	if lerr == nil {
		defer lg.Close()
		stderr = lg.TextWriter("nmb-netd: ")
	} else {
		_, _ = fmt.Fprintf(stderr, "nmb-netd: log_unstructured %v\n", lerr)
	}
	logf := func(code string) { _, _ = fmt.Fprintf(stderr, "nmb-netd: %s\n", code) }
	refuse := func(why string, err error) int {
		_, _ = fmt.Fprintf(stderr, "nmb-netd: refused: %s: %v\n", why, err)
		return 1
	}
	uid, ok := ooklasvc.LookupUID(readSmall(passwdPath), peerUser)
	if !ok {
		return refuse("no_user", fmt.Errorf("%s", peerUser))
	}
	h, why, err := openSystem()
	if err != nil {
		return refuse(why, err)
	}
	defer h.close()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	clk := clock.New(nil, nil)
	b, ln := h.b, h.ln
	loop := newLoop(kernel{b, h.w}, h.sys, h.fw, h.fwd, clk, stderr)
	go func() { _ = h.w.Run(ctx); stop() }()
	go loop.Run(ctx)
	sc := newStation(loop.Mode.net, func() bool { st := loop.Status(); return st.Mode != nil && st.Mode.Active == link.ModeRouter }, clk, logf)
	stationDone := make(chan struct{})
	go func() { sc.run(ctx, clk); close(stationDone) }()
	gc, guestDone := startGuest(ctx, loop, kernel{b, h.w}, clk, logf)
	defer func() { stop(); <-stationDone; <-guestDone }() // wpa_supplicant ends with netd
	s := &Server{Listener: ln, PeerUIDs: []uint32{0, uid}, VPNUIDs: vpnUIDs(uid), Iperf3UIDs: serviceUIDs(iperf3User, uid), Iperf3: loop.Iperf3Set,
		OVPNUIDs: serviceUIDs(ovpnUser, uid), OVPN: loop.OVPNCall, Status: loop.Status, Mode: loop.Mode.Call,
		VPN: loop.VPNCall, Net: loop.Mode.NetCall, Forward: loop.ForwardCall, Flood: loop.FloodSet, Wifi: sc.wifiReader(), Station: sc.call, Guest: gc.call, Portal: gc.portal.call, Clock: clk, Logf: logf}
	s.DNSTest = DNSTester{Plan: loop.Mode.net.dnsPlan, Line: func() []netip.Addr { return dhcpd.DNSFrom(readSmall) }, Ask: AskUDP, Clock: clk}.Run
	lanDev := NewLANDevices(b, loop.Status, clk)
	lanDev.Extra = gc.linkUp
	defer lanDev.Scanner.Stop()
	s.LAN = lanDev.Call
	go (&MDNS{Links: lanDev.ServedLinks, Cache: lanDev.MDNS, Clock: clk, Open: listenMDNS}).Run(ctx) // listens only
	if lerr == nil {
		s.Log = lg
	}
	if err := s.Serve(ctx); err != nil {
		return refuse("serve", err)
	}
	return 0
}

// startGuest runs the guest receiver (GAPS-6 item 1) until ctx ends; done closes then.
func startGuest(ctx context.Context, loop *Loop, k kernel, clk clock.Clock, logf func(string)) (*guestCtl, chan struct{}) {
	gc := newGuest(loop.Mode.net, k, func() string { return loop.Status().Measuring.Link }, clk, logf)
	done := make(chan struct{})
	go func() { gc.run(ctx); close(done) }()
	return gc, done
}

// wifiReader reads the Wi-Fi status with this station's state filled in.
func (c *stationCtl) wifiReader() func(context.Context) WifiStatus {
	return func(ctx context.Context) WifiStatus {
		st := ReadWifi(ctx)
		s := c.st.Refresh(ctx)
		st.Station = &s
		return st
	}
}

// sysHandles are the kernel handles nmb-netd --serve runs on.
type sysHandles struct {
	b      *rtnl.Backend
	w      *rtnl.Watcher
	sys    *tune.Sysctl
	ln     *net.UnixListener
	fw     *nft.Conn
	fwd    *nft.Forwarding
	closer []func() error
}

// openSystem opens netlink, the watcher, sysctl, the status socket and nftables in that order;
// on failure it closes what it opened and says which step failed.
func openSystem() (*sysHandles, string, error) {
	h := &sysHandles{}
	fail := func(why string, err error) (*sysHandles, string, error) {
		h.close()
		return nil, why, err
	}
	var err error
	if h.b, err = rtnl.Open(); err != nil {
		return fail("netlink", err)
	}
	h.closer = append(h.closer, h.b.Close)
	if h.w, err = rtnl.NewWatcher(h.b); err != nil {
		return fail("watch", err)
	}
	if h.sys, err = tune.Open(tune.ProcSys); err != nil {
		return fail("sysctl", err)
	}
	h.closer = append(h.closer, h.sys.Close)
	if h.ln, err = listen(); err != nil {
		return fail("listen", err)
	}
	if h.fw, err = nft.Open(); err != nil {
		return fail("nftables", err)
	}
	h.closer = append(h.closer, h.fw.Close)
	if h.fwd, err = nft.OpenForwarding(tune.ProcSys); err != nil {
		return fail("forwarding", err)
	}
	h.closer = append(h.closer, h.fwd.Close)
	return h, "", nil
}

// close closes the handles in reverse order of opening.
func (h *sysHandles) close() {
	for i := len(h.closer) - 1; i >= 0; i-- {
		_ = h.closer[i]()
	}
	h.closer = nil
}

func listen() (*net.UnixListener, error) {
	_ = os.Remove(SocketPath) // a stale socket in our own runtime folder
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: SocketPath, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(SocketPath, 0o666); err != nil { // #nosec G302 -- SO_PEERCRED is the gate
		_ = ln.Close()
		return nil, err
	}
	return ln, nil
}

// kernel joins the backend (writes) and the watcher (snapshots).
type kernel struct {
	*rtnl.Backend
	*rtnl.Watcher
}

// newLoop is the loop with the firewall controller and the mode part over the system's files.
func newLoop(k kernel, sys *tune.Sysctl, fw *nft.Conn, fwd *nft.Forwarding, clk clock.Clock, stderr io.Writer) *Loop {
	logf := func(code string) { _, _ = fmt.Fprintf(stderr, "nmb-netd: %s\n", code) }
	ctl := &firewall.Controller{Backend: fw, Conns: sockdiag.Established, State: OwnerLinksFile, Forward: fwd, AcceptRA: acceptRA,
		Enforce: func() (bool, string) { return speedconf.FirewallEnforce(speedconf.Source{Folder: ConfFolder}) },
		Flood: func() firewall.FloodConfig {
			return floodConfig(speedconf.FirewallFlood(speedconf.Source{Folder: ConfFolder}))
		},
		Iperf3: func() bool { return iperf3Open(Iperf3File) },
		Clock:  clk}
	modeLog := func(f string, a ...any) { _, _ = fmt.Fprintf(stderr, "nmb-netd: "+f+"\n", a...) }
	mc := NewModeCtl(ctl, k, k.Backend, mode.FileStore{Path: PendingFile}, ModeFile, func() int64 { return clk.Wall().Unix() }, modeLog).
		WithLAN(lanPlan).WithDHCP(func(link string, mac [6]byte, p dhcpd.Plan) DHCPServer {
		return dhcpd.NewService(link, mac, p, clk, &dhcpd.LeaseFile{Path: LeaseFile})
	}, func() []netip.Addr { return dhcpd.DNSFrom(readSmall) }).WithLANFile(LANFile).
		WithWAN(wanPlan, k.Backend, func(link string) (dhcpc.Conn, error) { return dhcpc.Open(link) }, clk, logf).
		WithPPPoE(PPPoEParts{
			Disc: func(link string) (pppoe.DiscConn, error) { return pppoe.OpenDisc(link) },
			Open: func(link string, p pppoe.Peer, mru int) (pppoe.Session, error) { return pppoe.OpenKernel(link, p, mru) },
			Index: func(name string) (int32, error) {
				ifi, err := net.InterfaceByName(name)
				if err != nil {
					return 0, err
				}
				return int32(ifi.Index), nil // #nosec G115 -- an interface index
			}}).
		WithWANLease(WANLeaseFile, func(link string, mac [6]byte) dhcpc.Prober { return dhcpc.ARPProber(link, mac, clk) }).
		WithNet(speedconf.Source{Folder: ConfFolder}, NetFile, NetPendingFile).
		WithTopo(k.Backend, heldWired(os.DirFS("/")))
	mc.topoFile = TopoFile
	mc.WithLAN(mc.net.lanPlan)
	mc.WithAP(mc.net.apLink, func(link string, mac [6]byte, p dhcpd.Plan) DHCPServer {
		return dhcpd.NewService(link, mac, p, clk, &dhcpd.LeaseFile{Path: APLeaseFile})
	})
	mc.ap.wanPlan = mc.wanPlanAuto
	mc.WithAuto(realAutoProbe(clk), clk)
	mc.WithUSB(ClassNet)
	l := &Loop{Kernel: k, Tuner: sys, Clock: clk, Logf: logf, Firewall: ctl, Mode: mc, ForwardsFile: ForwardsFile, FloodFile: FloodFile, Iperf3File: Iperf3File,
		Memory: link.MemoryProfile("auto", MemTotal(readSmall(meminfoPath)))}
	l.Uplinks = mc.net.uplinkPlan
	l.Echo = func(link string, target netip.Addr, wait time.Duration) error {
		return uplink.Check(clk, link, target, wait)
	}
	ctl.LAN = l.lanPrefix // every step checks the forwards against the live LAN plan
	return l
}

// vpnUIDs is nmb-wg's uid when that user exists (and is neither root nor nmbd).
func vpnUIDs(nmbd uint32) []uint32 { return serviceUIDs(vpnUser, nmbd) }

// serviceUIDs is a service user's uid when that user exists (and is neither root nor nmbd).
func serviceUIDs(user string, nmbd uint32) []uint32 {
	if u, ok := ooklasvc.LookupUID(readSmall(passwdPath), user); ok && u != 0 && u != nmbd {
		return []uint32{u}
	}
	return nil
}

// acceptRA reads net.ipv6.conf.<link>.accept_ra; the name is of the ifname grammar, so it is
// one path element.
func acceptRA(name string) (int, bool) {
	if !nft.ValidName(name) {
		return 0, false
	}
	v, err := strconv.Atoi(string(bytes.TrimSpace(readSmall(ipv6Conf + "/" + name + "/accept_ra"))))
	return v, err == nil
}

// wanPlan is router mode's WAN from root's [network] keys, checked before any change.
func wanPlan() (wanplan.Config, error) {
	raw, code := speedconf.SectionValues(speedconf.Source{Folder: ConfFolder}, "network", wanplan.Keys)
	if code != "" {
		return wanplan.Config{}, fmt.Errorf("settings: %s", code)
	}
	return wanplan.Load(raw)
}

// lanPlan is router mode's LAN from root's [network] keys, checked before any change.
func lanPlan() (lan.Config, error) {
	raw, code := speedconf.SectionValues(speedconf.Source{Folder: ConfFolder}, "network", lan.Keys)
	if code != "" {
		return lan.Config{}, fmt.Errorf("settings: %s", code)
	}
	return lan.Load(raw)
}

// internetFrom tells whether a TCP connection to a public resolver opens from src (the WAN
// port's own address: Wi-Fi or USB internet does not count; Python auto_mode._internet).
func internetFrom(ctx context.Context, src netip.Addr) bool {
	d := net.Dialer{LocalAddr: net.TCPAddrFromAddrPort(netip.AddrPortFrom(src, 0))}
	for _, to := range []string{"1.1.1.1:443", "8.8.8.8:53"} {
		if c, err := d.DialContext(ctx, "tcp4", to); err == nil {
			_ = c.Close()
			return true
		}
	}
	return false
}

// realAutoProbe is auto mode's probes on the box's sockets.
func realAutoProbe(clk clock.Clock) AutoProbe {
	return AutoProbe{
		Offer: func(ctx context.Context, link string, mac [6]byte, self netip.Addr) (bool, error) {
			return dhcpc.OfferProbe(ctx, link, mac, self, clk) // packet socket: heard without an IPv4 address
		},
		PADO: func(ctx context.Context, link, service string) bool {
			d, err := pppoe.OpenDisc(link)
			if err != nil {
				return false
			}
			defer func() { _ = d.Close() }()
			return pppoe.Answers(ctx, d, clk, service)
		},
		Internet: internetFrom}
}
