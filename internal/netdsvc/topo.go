//go:build !router

package netdsvc

import (
	"context"
	"io/fs"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"nmb/internal/clock"
	"nmb/internal/netd/dhcpc"
	"nmb/internal/netd/topo"
	"nmb/netd/link"
	"nmb/platform/linux/rtnl"
)

// LAN passthrough and link aggregation in standalone mode (package GAPS-6 item 7, topo.go of
// internal/netd/topo). A [network] change goes through net.set, so it is undone unless confirmed
// within the confirm time. Besides, netd undoes its own build when the box's address does not
// come back on the top-most device within topoLinkWait (safe rollback if the link is lost), and
// never takes a port another network manager holds (the management address is never stranded).

// TopoFile is the published topology: the traffic gate reads its monitor device.
const (
	TopoFile     = "/run/nmb-netd/topology.json"
	topoLinkWait = 90 * time.Second
	topoMetric   = 50 // link.RoleWired's metric: the box's own route
)

// The topology states (TopoView.State).
const (
	TopoOff        = "off"
	TopoRefused    = "refused"
	TopoBuilding   = "building"
	TopoUp         = "up"
	TopoFailed     = "failed"
	TopoRolledBack = "rolled_back" // the address did not come back: the ports are as before
)

// TopoView is the topology in netd's status.
type TopoView struct {
	State   string   `json:"state"`
	Codes   []string `json:"codes,omitempty"`
	IPDev   string   `json:"ip_device,omitempty"`
	Monitor string   `json:"monitor_device,omitempty"`
	Members []string `json:"members,omitempty"`
	Addr    string   `json:"addr,omitempty"`
}

// TopoKernel makes and removes the devices (rtnl.Backend; a fake in tests).
type TopoKernel interface {
	LinkCreate(ctx context.Context, kind, name, alias string) error
	LinkCreateBond(ctx context.Context, name, alias string, p rtnl.BondParams) error
	LinkSetMaster(ctx context.Context, index, master int32) error
	LinkSetUp(ctx context.Context, index int32, up bool) error
	LinkByName(ctx context.Context, name string) (rtnl.Link, error)
	LinkDeleteOwned(ctx context.Context, index int32, kind string) error
}

type topoRun struct {
	cfg    topo.Config
	key    string
	view   TopoView
	dhcp   *dhcpc.Client
	cancel context.CancelFunc
	done   chan struct{}
	since  clock.Mono
}

// WithTopo gives standalone mode its passthrough and aggregation (k nil: never built).
func (m *ModeCtl) WithTopo(k TopoKernel, held func(port string, index int32) string) *ModeCtl {
	m.topoK, m.topoHeld = k, held
	return m
}

// topoSync builds, keeps, checks or removes the topology (every settings change and tick).
func (m *ModeCtl) topoSync(ctx context.Context, now clock.Mono) {
	if m.topoK == nil || m.ap.k == nil {
		return
	}
	s := m.ap.k.Current()
	if s == nil {
		return
	}
	cfg, codes, key := m.topoWant(s)
	r := m.topo
	switch {
	case r != nil && r.key == key:
		m.topoWatch(ctx, now)
		return
	case r != nil:
		m.topoTeardown(ctx)
	}
	switch {
	case !cfg.Active():
		m.topo = nil
	case len(codes) > 0:
		m.topo = &topoRun{key: key, view: TopoView{State: TopoRefused, Codes: codes}}
	default:
		m.topoBuild(ctx, cfg, key, now)
	}
	m.topoPublish()
}

// topoRefusal is the first refusal code of the stored topology request ("" none or not asked).
func (m *ModeCtl) topoRefusal() string {
	if m.topoK == nil || m.ap.k == nil {
		return ""
	}
	s := m.ap.k.Current()
	if s == nil {
		return ""
	}
	if cfg, codes, _ := m.topoWant(s); cfg.Active() && len(codes) > 0 {
		return codes[0]
	}
	return ""
}

// topoWant is the request with its refusal codes and a key of everything it depends on.
func (m *ModeCtl) topoWant(s *rtnl.Snapshot) (topo.Config, []string, string) {
	raw, _, err := netValues(m.net.root, m.net.store, append([]string{"wan_interface"}, topo.Keys...))
	if err != nil {
		return topo.Config{}, nil, "plan_invalid"
	}
	up := raw["wan_interface"]
	delete(raw, "wan_interface")
	if up == "" || up == "auto" {
		up = m.uplinkPort(s)
	}
	cfg, err := topo.Load(raw, up)
	if err != nil {
		return topo.Config{Passthrough: true}, []string{topo.CodeLAGMode}, "plan_invalid"
	}
	held := func(p string) string { return m.topoHeld(p, linkIndex(s, p)) }
	codes := topo.Check(cfg, wiredPorts(s), m.sw.Active() == link.ModeStandalone, held)
	return cfg, codes, strings.Join(append(cfg.Members(), cfg.IPDevice(), strconv.Itoa(int(cfg.Mode)), strconv.Itoa(int(cfg.Hash))), ",")
}

// uplinkPort is the wired port of the default route (the box's uplink), or "".
func (m *ModeCtl) uplinkPort(s *rtnl.Snapshot) string {
	for _, r := range s.Routes {
		if r.Default() && r.Table == rtnl.TableMain {
			if l, ok := s.Links[r.Link]; ok && l.Kind == "" {
				return l.Name
			}
		}
	}
	return ""
}

// topoBuild makes the bond and the bridge, puts the ports in and starts the DHCP client on the
// top-most device. Any failure removes what was made.
func (m *ModeCtl) topoBuild(ctx context.Context, cfg topo.Config, key string, now clock.Mono) {
	r := &topoRun{cfg: cfg, key: key, since: now, view: TopoView{State: TopoBuilding, IPDev: cfg.IPDevice(),
		Monitor: cfg.Monitor(), Members: cfg.Members()}}
	m.topo = r
	if err := m.topoLinks(ctx, cfg); err != nil {
		m.topoTeardown(ctx)
		m.topo = &topoRun{key: key, view: TopoView{State: TopoFailed, Codes: []string{"build_failed"}}}
		return
	}
	m.topoDHCP(r)
}

func (m *ModeCtl) topoLinks(ctx context.Context, cfg topo.Config) error {
	k := m.topoK
	if cfg.LAG {
		if err := k.LinkCreateBond(ctx, topo.BondName, topo.BondAlias, rtnl.BondParams{Mode: cfg.Mode, Hash: cfg.Hash, LACPFast: true}); err != nil {
			return err
		}
		if err := m.enslave(ctx, topo.BondName, cfg.LAGPorts); err != nil {
			return err
		}
	}
	if cfg.Passthrough {
		if err := k.LinkCreate(ctx, "bridge", topo.BridgeName, topo.BridgeAlias); err != nil {
			return err
		}
		if err := m.enslave(ctx, topo.BridgeName, append([]string{cfg.UplinkDevice()}, cfg.Ports...)); err != nil {
			return err
		}
	}
	return nil
}

// enslave puts ports into master (each down while it moves) and brings all up.
func (m *ModeCtl) enslave(ctx context.Context, master string, ports []string) error {
	k := m.topoK
	ml, err := k.LinkByName(ctx, master)
	if err != nil {
		return err
	}
	for _, p := range ports {
		l, err := k.LinkByName(ctx, p)
		if err != nil {
			return err
		}
		_ = k.LinkSetUp(ctx, l.Index, false)
		if err := k.LinkSetMaster(ctx, l.Index, ml.Index); err != nil {
			return err
		}
		if err := k.LinkSetUp(ctx, l.Index, true); err != nil {
			return err
		}
	}
	return k.LinkSetUp(ctx, ml.Index, true)
}

// topoDHCP runs netd's DHCP client on the top-most device: the box's address and its route.
func (m *ModeCtl) topoDHCP(r *topoRun) {
	ifi, err := net.InterfaceByName(r.cfg.IPDevice())
	if err != nil || len(ifi.HardwareAddr) != 6 || m.ap.wanOpen == nil || m.ap.wanW == nil {
		return
	}
	conn, err := m.ap.wanOpen(r.cfg.IPDevice())
	if err != nil {
		return
	}
	c := &dhcpc.Client{MAC: [6]byte(ifi.HardwareAddr), Clock: m.ap.clk, Conn: conn, Logf: m.ap.wanLogf,
		Apply: guestHost{w: m.ap.wanW, idx: int32(ifi.Index), metric: topoMetric}} // #nosec G115 -- an interface index
	ctx, cancel := context.WithCancel(context.Background())
	r.dhcp, r.cancel, r.done = c, cancel, make(chan struct{})
	go func() { c.Run(ctx); close(r.done) }()
}

// topoWatch marks the topology up once the address is back, and rolls it back when it is not
// back within topoLinkWait.
func (m *ModeCtl) topoWatch(ctx context.Context, now clock.Mono) {
	r := m.topo
	if r == nil || r.view.State != TopoBuilding && r.view.State != TopoUp {
		return
	}
	if r.dhcp != nil {
		if s := r.dhcp.Status(); s.Lease != nil {
			r.view.State, r.view.Addr = TopoUp, s.Lease.Addr.String()
			m.topoPublish()
			return
		}
	}
	if r.view.State == TopoBuilding && now.Sub(r.since) >= topoLinkWait {
		key := r.key
		m.topoTeardown(ctx)
		m.topo = &topoRun{key: key, view: TopoView{State: TopoRolledBack, Codes: []string{"no_address"}}}
		m.topoPublish()
	}
}

// topoTeardown ends the client and removes the bridge and the bond (NMB's own only); the ports
// come out of them and stay up, so their own manager takes them back.
func (m *ModeCtl) topoTeardown(ctx context.Context) {
	r := m.topo
	if r == nil {
		return
	}
	if r.cancel != nil {
		r.cancel()
		<-r.done
	}
	for _, d := range []struct{ name, kind string }{{topo.BridgeName, "bridge"}, {topo.BondName, "bond"}} {
		if l, err := m.topoK.LinkByName(ctx, d.name); err == nil {
			_ = m.topoK.LinkDeleteOwned(ctx, l.Index, d.kind)
		}
	}
	for _, p := range r.cfg.Members() {
		if l, err := m.topoK.LinkByName(ctx, p); err == nil {
			_ = m.topoK.LinkSetUp(ctx, l.Index, true)
		}
	}
	m.topo = nil
}

// topoView is the status part.
func (m *ModeCtl) topoView() *TopoView {
	if m.topo == nil {
		return nil
	}
	v := m.topo.view
	return &v
}

// topoPublish writes TopoFile (or removes it when nothing runs): {ip_device, monitor_device}.
func (m *ModeCtl) topoPublish() {
	if m.topoFile == "" {
		return
	}
	v := m.topoView()
	if v == nil || v.State != TopoUp && v.State != TopoBuilding {
		_ = os.Remove(m.topoFile)
		return
	}
	b := []byte(`{"ip_device":"` + v.IPDev + `","monitor_device":"` + v.Monitor + `"}`)
	tmp := m.topoFile + ".tmp"
	if os.WriteFile(tmp, b, 0o644) == nil && os.Chmod(tmp, 0o644) == nil { // #nosec G302 G306 -- nmbd reads it (the unit's UMask would hide it); no secret
		_ = os.Rename(tmp, m.topoFile)
	}
}

// heldWired names the manager holding a wired port ("" none): systemd-networkd configures it,
// NetworkManager manages it, or netplan generated a file for it.
func heldWired(root fs.FS) func(port string, index int32) string {
	return func(port string, index int32) string {
		idx := strconv.Itoa(int(index))
		switch {
		case fileHas(root, "run/systemd/netif/links/"+idx, "ADMIN_STATE=") && !fileHas(root, "run/systemd/netif/links/"+idx, "ADMIN_STATE=unmanaged"):
			return "systemd-networkd"
		case fileHas(root, "run/NetworkManager/devices/"+idx, "managed=true"):
			return "NetworkManager"
		case netplanNames(root, port):
			return "netplan"
		}
		return ""
	}
}

func fileHas(root fs.FS, p, text string) bool {
	b, err := fs.ReadFile(root, p)
	return err == nil && strings.Contains(string(b), text)
}

func netplanNames(root fs.FS, port string) bool {
	ents, _ := fs.ReadDir(root, "run/netplan")
	for _, e := range ents {
		if strings.Contains(e.Name(), port) {
			return true
		}
	}
	return false
}
