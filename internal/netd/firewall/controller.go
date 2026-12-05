package firewall

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"slices"
	"sort"
	"strings"

	"nmb/internal/clock"
	"nmb/platform/linux/nft"
	"nmb/platform/linux/rtnl"
	"nmb/platform/linux/sockdiag"
)

// States of the status (5.10, with "off" and "refused" for the enforce switch).
const (
	StateOff        = "off"
	StateRefused    = "refused"
	StateVerified   = "verified"
	StateUnverified = "unverified"
)

// Reasons.
const (
	ReasonNoOwnerLink = "no_owner_link"
	ReasonOwnerRead   = "owner_unreadable"
	ReasonApply       = "apply_failed"
	ReasonVerify      = "verify_failed"
	ReasonRemove      = "remove_failed"
)

// Backend is what the controller needs of platform/linux/nft.
type Backend interface {
	Apply(ctx context.Context, tables []nft.Table) error
	Verify(ctx context.Context, t nft.Table) (string, error)
	Remove(ctx context.Context, names []string) error
}

// Status is the controller's state for netd's status.
type Status struct {
	State      string       `json:"state"`
	Reason     string       `json:"reason,omitempty"`
	Enforce    bool         `json:"enforce"`
	OwnerLinks []string     `json:"owner_links"`
	Uplinks    []string     `json:"uplinks"`
	Foreign    []string     `json:"foreign"`
	Rules      int          `json:"rules"`
	Router     *RouterLinks `json:"router,omitempty"`
	VPN        *VPNStatus   `json:"vpn,omitempty"`
	OVPN       *VPNStatus   `json:"ovpn,omitempty"` // OpenVPN (N-14b)
	Forwarding bool         `json:"forwarding"`
	FwdOwners  []string     `json:"forwarding_owners"`
	// PortForwards is the number of port forwards in nmb_nat (router mode only).
	PortForwards int `json:"port_forwards,omitempty"`
	// ForwardsOff are the kept forwards left out of nmb_nat, with the reason.
	ForwardsOff []ForwardOff `json:"port_forwards_off,omitempty"`
	// Iperf3 is true when the iPerf3 server's port is open to the owner's side: on the owner's
	// links, or router mode's LAN (package G3c).
	Iperf3 bool `json:"iperf3_open,omitempty"`
	// Flood is nmb_flood's state, counters and alert (SEC-FLOOD).
	Flood *FloodStatus `json:"flood,omitempty"`
}

// ForwardSetter writes ip_forward (nft.Forwarding).
type ForwardSetter interface {
	Set(key string, on bool) error
}

// Controller decides and applies; one goroutine (netd's loop) calls Step.
type Controller struct {
	Backend Backend
	Enforce func() (bool, string)                                              // [firewall] enforce and why it is false
	Conns   func(ctx context.Context, ports []uint16) ([]sockdiag.Conn, error) // the owner's connections
	State   string                                                             // file of the owner's links ("": not kept)
	Forward ForwardSetter                                                      // nil: forwarding is never written
	// AcceptRA reads net.ipv6.conf.<link>.accept_ra (nil: IPv6 forwarding is never switched on).
	AcceptRA func(link string) (int, bool)
	// LAN is router mode's live LAN prefix, against which every step checks the port forwards
	// (nil or invalid: no forward is applied).
	LAN func() netip.Prefix
	// Flood reads the flood bounds (firewall.* keys; nil: the defaults). Clock times the flood
	// alert (nil: no rate, no alert).
	Flood func() FloodConfig
	Clock clock.Clock
	// Iperf3 reports whether the box's iPerf3 server is on (netd's own file, package G3c; nil:
	// off): its port then opens on the owner's links (iperf3.go).
	Iperf3 func() bool

	router    *RouterLinks
	forwards  []PortForward // port forwards (router mode only)
	fwdOwners map[string]bool
	fwdOn     bool
	fwd6On    bool

	vpn         *VPN
	vpnOK       bool   // nmb_vpn is in the kernel and verified
	vpnApplied  string // canonical text of nmb_vpn in the kernel ("": none)
	ovpn        *OVPN
	ovpnOK      bool   // nmb_ovpn is in the kernel and verified
	ovpnApplied string // canonical text of nmb_ovpn in the kernel ("": none)
	raOK        bool   // the uplinks keep their router adverts with IPv6 forwarding on

	flood floodState

	owner   []string
	applied string // canonical text of what is in the kernel ("": nothing of ours)
	st      Status
}

// Status is the newest status.
func (c *Controller) Status() Status { return c.st }

// Step recomputes the model from the snapshot and makes the kernel match it.
func (c *Controller) Step(ctx context.Context, s *rtnl.Snapshot) {
	defer c.forwarding()
	on, code := c.Enforce()
	on = on || c.router != nil // router mode never runs without its firewall
	links, vpn, ovpn := c.roles(s)
	defer func() {
		c.vpnStep(ctx, s, links)
		c.ovpnStep(ctx, s, links)
		c.floodStep(ctx, links)
		c.raOK = c.raSafe(links)
	}()
	c.st = Status{Enforce: on, OwnerLinks: []string{}, Uplinks: names(links, untrusted), Foreign: names(links, func(r string) bool { return r == RoleForeign }), Router: c.router}
	if !on {
		c.off(ctx, code)
		return
	}
	if err := c.learnOwner(ctx, s); err != nil {
		c.refuse(ReasonOwnerRead)
		return
	}
	owner := present(c.owner, links)
	if len(owner) == 0 {
		c.refuse(ReasonNoOwnerLink)
		return
	}
	c.st.OwnerLinks = owner
	c.enforce(ctx, c.model(links, owner, vpn, ovpn))
}

// roles are the links with their roles, router, VPN and OpenVPN ones included; vpn and ovpn say
// whether those tunnels are up.
func (c *Controller) roles(s *rtnl.Snapshot) (links []Link, vpn, ovpn bool) {
	links = Roles(s)
	if c.router != nil {
		links = WithRouter(links, *c.router)
	}
	vpn = c.vpn != nil && vpnLink(s)
	if vpn {
		links = WithVPN(links)
	}
	ovpn = c.ovpn != nil && ovpnLink(s)
	if ovpn {
		links = WithOVPN(links)
	}
	return links, vpn, ovpn
}

// model is the ruleset to enforce for the links and owner links; it records the port forwards
// and iperf3 state in the status.
func (c *Controller) model(links []Link, owner []string, vpn, ovpn bool) []nft.Table {
	var fwds []PortForward
	if c.router != nil {
		fwds, c.st.ForwardsOff = c.activeForwards()
		c.st.PortForwards = len(fwds)
	}
	model := Model(links, owner)
	if c.router != nil {
		model = RouterModel(links, owner, *c.router, fwds...)
	}
	if vpn {
		model = vpnInput(model, *c.vpn)
	}
	if ovpn {
		model = ovpnInput(model, *c.ovpn)
	}
	if c.iperfOn() {
		if c.router == nil {
			model = iperfInput(model, owner)
		}
		c.st.Iperf3 = true
	}
	return model
}

func names(links []Link, pick func(string) bool) []string {
	out := []string{}
	for _, l := range links {
		if pick(l.Role) {
			out = append(out, l.Name)
		}
	}
	return out
}

// off removes NMB's tables when they are there.
func (c *Controller) off(ctx context.Context, code string) {
	c.st.State, c.st.Reason = StateOff, code
	if c.applied == "" {
		return
	}
	if err := c.Backend.Remove(ctx, []string{TableGuard, TableHost, TableNAT}); err != nil {
		c.st.State, c.st.Reason = StateUnverified, ReasonRemove
		return
	}
	c.applied = ""
}

// refuse applies nothing new. Tables of an earlier enforce stay as they are: they hold the
// owner links they were made with, so removing or changing them could only close more.
func (c *Controller) refuse(reason string) {
	c.st.State, c.st.Reason = StateRefused, reason
	if c.applied != "" {
		c.st.Reason += "_tables_kept"
	}
}

func (c *Controller) enforce(ctx context.Context, model []nft.Table) {
	if c.router == nil && c.applied != "" && strings.Contains(c.applied, TableNAT) {
		if err := c.Backend.Remove(ctx, []string{TableNAT}); err != nil {
			c.st.State, c.st.Reason = StateUnverified, ReasonRemove
			return
		}
		c.applied = ""
	}
	text := ""
	for _, t := range model {
		text += nft.Text(t)
		for _, ch := range t.Chains {
			c.st.Rules += len(ch.Rules)
		}
	}
	if text != c.applied {
		if err := c.Backend.Apply(ctx, model); err != nil {
			c.st.State, c.st.Reason = StateUnverified, ReasonApply
			return
		}
		c.applied = text
	}
	c.st.State = StateVerified
	c.verify(ctx, model)
}

// verify compares the kernel with the model after every apply and on every step (N02-R06).
func (c *Controller) verify(ctx context.Context, model []nft.Table) {
	for _, t := range model {
		if d, err := c.Backend.Verify(ctx, t); d != "" || err != nil {
			c.st.State, c.st.Reason = StateUnverified, ReasonVerify
			c.applied = "stale:" + c.applied // applied again at the next step; still ours to remove
			return
		}
	}
}

// learnOwner adds the links of the connections to SSH and the web port now open; the list is
// kept (State) so a restart without a session keeps them open.
func (c *Controller) learnOwner(ctx context.Context, s *rtnl.Snapshot) error {
	if c.owner == nil {
		c.owner = c.load()
	}
	conns, err := c.Conns(ctx, []uint16{PortSSH, PortWeb})
	if err != nil {
		return err
	}
	added := false
	for _, cn := range conns {
		if n := linkOf(s, cn.Local.Addr()); n != "" && n != "lo" && !slices.Contains(c.owner, n) {
			c.owner = append(c.owner, n)
			added = true
		}
	}
	if added {
		sort.Strings(c.owner)
		c.save()
	}
	return nil
}

// linkOf is the link holding a local address (the strong-host rule makes it the arrival link).
func linkOf(s *rtnl.Snapshot, a netip.Addr) string {
	for _, x := range s.Addrs {
		if x.Prefix.Addr() == a.Unmap() {
			return s.Links[x.Link].Name
		}
	}
	return ""
}

func present(owner []string, links []Link) []string {
	out := []string{}
	for _, o := range owner {
		if slices.ContainsFunc(links, func(l Link) bool { return l.Name == o }) {
			out = append(out, o)
		}
	}
	return out
}

const maxOwnerLinks = 16

func (c *Controller) load() []string {
	if c.State == "" {
		return []string{}
	}
	b, err := readSmall(c.State)
	var v struct {
		Links []string `json:"links"`
	}
	if err != nil || json.Unmarshal(b, &v) != nil || len(v.Links) > maxOwnerLinks {
		return []string{}
	}
	out := []string{}
	for _, n := range v.Links {
		if nft.ValidName(n) {
			out = append(out, n)
		}
	}
	return out
}

func (c *Controller) save() {
	if c.State == "" {
		return
	}
	links := c.owner
	if len(links) > maxOwnerLinks {
		links = links[len(links)-maxOwnerLinks:]
	}
	b, _ := json.Marshal(struct {
		Format string   `json:"format"`
		Links  []string `json:"links"`
	}{"nmb-owner-links/1", links})
	tmp := c.State + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, c.State)
	}
}

func readSmall(p string) ([]byte, error) {
	f, err := os.Open(p) // #nosec G304 -- netd's own state file
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b := make([]byte, 4097)
	n, _ := f.Read(b)
	if n > 4096 {
		return nil, errors.New("owner links file too large")
	}
	return []byte(strings.TrimSpace(string(b[:n]))), nil
}
