//go:build !router

package tailscale

import (
	"cmp"
	"encoding/json"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"
)

// States (brief N-15g 4; N-15 4.2). States are data, never translated text.
const (
	StateNotRunning   = "not_running"
	StateStarting     = "starting"
	StateNeedsLogin   = "needs_login"
	StateNeedsApprove = "needs_approval"
	StateRunning      = "running"
	StateStopped      = "stopped"
	StateKeyExpired   = "key_expired"
	StateOtherUser    = "in_use_other_user"
	StateError        = "error"
	StateUnknown      = "unknown"
)

// Bounds of what is shown.
const (
	MaxPeersShown   = 100 // the owner's page lists them (TS-UI); the count is of all
	maxExitOptions  = 64
	maxRoutesShown  = 64
	maxDNSName      = 253
	maxHostName     = 63
	maxOS           = 32
	maxLoginURL     = 2048
	maxNodeID       = 64
	maxPeersCounted = 100000
)

// loginHosts are the documented hosts of Tailscale's own control for the login link (N-15 4.1,
// O-18: ipn/prefs.go IsLoginServerSynonym, cmd/tailscale/cli/up.go).
var loginHosts = []string{"login.tailscale.com", "controlplane.tailscale.com"}

// Peer is one tailnet member as shown.
type Peer struct {
	Name     *string  `json:"name"`
	DNSName  *string  `json:"dns_name"`
	IPs      []string `json:"ips"`
	OS       *string  `json:"os"`
	Online   *bool    `json:"online"`
	LastSeen *string  `json:"last_seen"`
	ExitNode bool     `json:"exit_node"`
}

// ExitOption is a peer that offers itself as exit node.
type ExitOption struct {
	ID     string  `json:"id"`
	Name   *string `json:"name"`
	Online *bool   `json:"online"`
}

// Status is what the box shows (unknown values are null, N15-R7).
type Status struct {
	State        string       `json:"state"`
	Online       *bool        `json:"online"`
	BackendState *string      `json:"backend_state"`
	IPv4         *string      `json:"tailscale_ipv4"`
	IPv6         *string      `json:"tailscale_ipv6"`
	IPs          []string     `json:"tailscale_ips"`
	DNSName      *string      `json:"magic_dns_name"`
	DNSSuffix    *string      `json:"magic_dns_suffix"`
	MagicDNS     *bool        `json:"magic_dns_enabled"`
	HostName     *string      `json:"hostname"`
	Version      *string      `json:"version"`
	KeyExpiry    *string      `json:"key_expiry"`
	LoginURL     *string      `json:"login_url"`
	PeersCount   *int         `json:"peers_count"`
	PeersOnline  *int         `json:"peers_online"`
	Peers        []Peer       `json:"peers"`
	ExitOptions  []ExitOption `json:"exit_node_options"`
	ExitNode     *string      `json:"exit_node"`
	ExitOnline   *bool        `json:"exit_node_online"`
	Prefs        *PrefsView   `json:"prefs"`
	Unexpected   bool         `json:"unexpected_range"`
	MeasuringVia bool         `json:"measuring_through_exit_node"`
	Code         *string      `json:"code"`
}

// PrefsView is the part of the preferences the box shows and changes.
type PrefsView struct {
	WantRunning       bool     `json:"want_running"`
	AcceptRoutes      bool     `json:"accept_routes"`
	AdvertiseExitNode bool     `json:"advertise_exit_node"`
	AdvertiseRoutes   []string `json:"advertise_routes"`
	ExitNodeID        *string  `json:"exit_node_id"`
	RunSSH            bool     `json:"tailscale_ssh"`
	AcceptDNS         bool     `json:"accept_dns"`
}

// rawPeer and rawStatus are the members of ipnstate.Status that are read (v1.104).
type rawPeer struct {
	ID             string
	HostName       string
	DNSName        string
	OS             string
	TailscaleIPs   []string
	Online         *bool
	LastSeen       *time.Time
	ExitNode       bool
	ExitNodeOption bool
	Expired        bool
	KeyExpiry      *time.Time
}

type rawStatus struct {
	Version        string
	BackendState   string
	AuthURL        string
	TailscaleIPs   []string
	Self           *rawPeer
	Peer           map[string]*rawPeer
	MagicDNSSuffix string
	CurrentTailnet *struct {
		MagicDNSSuffix  string
		MagicDNSEnabled bool
	}
	ExitNodeStatus *struct {
		ID     string
		Online bool
	}
}

// Parse turns tailscaled's status (and prefs, nil when unread) into what is shown at now.
// withLink: the login link is kept (the owner's web answer only).
func Parse(status, prefs []byte, now time.Time, withLink bool) (Status, error) {
	var r rawStatus
	if err := json.Unmarshal(status, &r); err != nil {
		return Status{}, err
	}
	s := Status{State: mapState(r.BackendState), BackendState: text(r.BackendState, 32),
		Version: text(r.Version, 64)}
	s.ownAddrs(r.TailscaleIPs)
	s.self(r.Self, now)
	s.online(r.Self)
	suffix := r.MagicDNSSuffix
	if r.CurrentTailnet != nil {
		on := r.CurrentTailnet.MagicDNSEnabled
		s.MagicDNS = &on
		if suffix == "" {
			suffix = r.CurrentTailnet.MagicDNSSuffix
		}
	}
	s.DNSSuffix = text(strings.TrimSuffix(suffix, "."), maxDNSName)
	if withLink && s.State == StateNeedsLogin {
		if u, ok := CheckLoginURL(r.AuthURL); ok {
			s.LoginURL = &u
		}
	}
	s.peers(r.Peer)
	if r.ExitNodeStatus != nil && validNodeID(r.ExitNodeStatus.ID) {
		id, on := r.ExitNodeStatus.ID, r.ExitNodeStatus.Online
		s.ExitNode, s.ExitOnline = &id, &on
		s.MeasuringVia = true
	}
	s.prefs(prefs)
	return s, nil
}

// self takes the box's own node: its names, key expiry (an expired key is the state).
func (s *Status) self(me *rawPeer, now time.Time) {
	if me == nil {
		return
	}
	s.DNSName = text(strings.TrimSuffix(me.DNSName, "."), maxDNSName)
	s.HostName = text(me.HostName, maxHostName)
	if me.KeyExpiry != nil && !me.KeyExpiry.IsZero() {
		v := me.KeyExpiry.UTC().Format(time.RFC3339)
		s.KeyExpiry = &v
		if s.State == StateRunning && me.KeyExpiry.Before(now) {
			s.State = StateKeyExpired
		}
	}
	if s.State == StateRunning && me.Expired {
		s.State = StateKeyExpired
	}
}

// prefs takes the readable prefs (nil when unread); an exit node set there means measuring via it.
func (s *Status) prefs(prefs []byte) {
	if prefs == nil {
		return
	}
	p, err := ParsePrefs(prefs)
	if err != nil {
		return
	}
	s.Prefs = &p
	if p.ExitNodeID != nil {
		s.MeasuringVia = true
	}
}

func mapState(b string) string {
	switch b {
	case "NoState", "Starting":
		return StateStarting
	case "NeedsLogin":
		return StateNeedsLogin
	case "NeedsMachineAuth":
		return StateNeedsApprove
	case "Running":
		return StateRunning
	case "Stopped":
		return StateStopped
	case "InUseOtherUser":
		return StateOtherUser
	}
	return StateUnknown
}

// online: true only running with Self.Online; null where nothing is to protect; else false.
func (s *Status) online(self *rawPeer) {
	switch s.State {
	case StateNeedsLogin, StateStopped, StateNotRunning:
		return
	}
	v := s.State == StateRunning && self != nil && self.Online != nil && *self.Online
	s.Online = &v
}

// ownAddrs keeps parsable addresses; one outside Tailscale's ranges is shown and flagged.
func (s *Status) ownAddrs(raw []string) {
	v4 := netip.MustParsePrefix("100.64.0.0/10")
	v6 := netip.MustParsePrefix("fd7a:115c:a1e0::/48")
	for _, t := range raw {
		a, err := netip.ParseAddr(t)
		if err != nil || len(s.IPs) >= 8 {
			continue
		}
		str := a.String()
		s.IPs = append(s.IPs, str)
		switch {
		case a.Is4() && s.IPv4 == nil:
			s.IPv4 = &str
		case a.Is6() && s.IPv6 == nil:
			s.IPv6 = &str
		}
		if !v4.Contains(a) && !v6.Contains(a) {
			s.Unexpected = true
		}
	}
}

// peers counts every peer and shows the first MaxPeersShown by name, and every exit option.
func (s *Status) peers(m map[string]*rawPeer) {
	if m == nil {
		return
	}
	list := make([]*rawPeer, 0, min(len(m), maxPeersCounted))
	for _, p := range m {
		if p != nil && len(list) < maxPeersCounted {
			list = append(list, p)
		}
	}
	slices.SortFunc(list, func(a, b *rawPeer) int {
		return cmp.Or(cmp.Compare(a.DNSName, b.DNSName), cmp.Compare(a.ID, b.ID))
	})
	n, on := len(list), 0
	s.PeersCount, s.PeersOnline = &n, &on
	s.Peers, s.ExitOptions = []Peer{}, []ExitOption{}
	for _, p := range list {
		if p.Online != nil && *p.Online {
			on++
		}
		if p.ExitNodeOption && validNodeID(p.ID) && len(s.ExitOptions) < maxExitOptions {
			s.ExitOptions = append(s.ExitOptions, ExitOption{ID: p.ID, Name: text(p.HostName, maxHostName), Online: p.Online})
		}
		if len(s.Peers) < MaxPeersShown {
			s.Peers = append(s.Peers, showPeer(p))
		}
	}
}

func showPeer(p *rawPeer) Peer {
	out := Peer{Name: text(p.HostName, maxHostName), DNSName: text(strings.TrimSuffix(p.DNSName, "."), maxDNSName),
		OS: text(p.OS, maxOS), Online: p.Online, ExitNode: p.ExitNode, IPs: []string{}}
	for _, t := range p.TailscaleIPs {
		if a, err := netip.ParseAddr(t); err == nil && len(out.IPs) < 4 {
			out.IPs = append(out.IPs, a.String())
		}
	}
	if p.LastSeen != nil && !p.LastSeen.IsZero() {
		v := p.LastSeen.UTC().Format(time.RFC3339)
		out.LastSeen = &v
	}
	return out
}

// text is a value as shown: nil when empty; cut to max bytes; every byte outside printable
// ASCII replaced by '?', so no surface can be given an escape sequence or markup start.
func text(v string, max int) *string {
	if v == "" {
		return nil
	}
	if len(v) > max {
		v = v[:max]
	}
	b := []byte(v)
	for i, c := range b {
		if c < 0x20 || c > 0x7e || c == '<' || c == '>' || c == '&' || c == '"' || c == '\'' || c == '\\' {
			b[i] = '?'
		}
	}
	out := string(b)
	return &out
}

// validNodeID: a tailcfg.StableNodeID as tailscaled gives it (letters and digits).
func validNodeID(id string) bool {
	if id == "" || len(id) > maxNodeID {
		return false
	}
	for _, c := range []byte(id) {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

// CheckLoginURL is N-15 4.1's check of the login link; ok false: not shown.
func CheckLoginURL(raw string) (string, bool) {
	if raw == "" || len(raw) > maxLoginURL {
		return "", false
	}
	for _, c := range []byte(raw) {
		if c <= 0x20 || c > 0x7e || c == '\\' {
			return "", false
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" {
		return "", false
	}
	if p := u.Port(); p != "" && p != "443" {
		return "", false
	}
	if !slices.Contains(loginHosts, u.Hostname()) {
		return "", false
	}
	return raw, true
}
