//go:build !router

package tailscale

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"
)

// MaxRoutes is the most advertised routes a change may carry (brief N-15g 4).
const MaxRoutes = 16

// default routes: advertising both is how tailscaled offers this node as an exit node.
var (
	exitV4 = netip.MustParsePrefix("0.0.0.0/0")
	exitV6 = netip.MustParsePrefix("::/0")
)

// Errors of a change's input (the web area answers invalid with the member).
var (
	ErrBadRoute    = errors.New("tailscale: advertise_routes: not a canonical, routable prefix")
	ErrBadExitNode = errors.New("tailscale: exit_node: not an exit node this tailnet offers")
)

// rawPrefs are the members of ipn.Prefs that are read.
type rawPrefs struct {
	WantRunning     bool
	RouteAll        bool
	ExitNodeID      string
	AdvertiseRoutes []string
	RunSSH          bool
	CorpDNS         bool
}

// ParsePrefs is the shown part of tailscaled's prefs.
func ParsePrefs(b []byte) (PrefsView, error) {
	var r rawPrefs
	if err := json.Unmarshal(b, &r); err != nil {
		return PrefsView{}, err
	}
	p := PrefsView{WantRunning: r.WantRunning, AcceptRoutes: r.RouteAll, RunSSH: r.RunSSH, AcceptDNS: r.CorpDNS, AdvertiseRoutes: []string{}}
	if validNodeID(r.ExitNodeID) {
		id := r.ExitNodeID
		p.ExitNodeID = &id
	}
	v4, v6 := false, false
	for _, t := range r.AdvertiseRoutes {
		pf, err := netip.ParsePrefix(t)
		switch {
		case err != nil:
		case pf == exitV4:
			v4 = true
		case pf == exitV6:
			v6 = true
		case len(p.AdvertiseRoutes) < maxRoutesShown:
			p.AdvertiseRoutes = append(p.AdvertiseRoutes, pf.String())
		}
	}
	p.AdvertiseExitNode = v4 && v6
	return p, nil
}

// Read is the status as shown, with the prefs (nil prefs on a read failure of the prefs only).
func (c *Client) Read(ctx context.Context, now time.Time, withLink bool) (Status, error) {
	raw, err := c.RawStatus(ctx)
	if err != nil {
		return Status{}, err
	}
	prefs, err := c.RawPrefs(ctx)
	if err != nil {
		prefs = nil
	}
	return Parse(raw, prefs, now, withLink)
}

// Change is one checked set of preference changes; a nil member is not changed.
type Change struct {
	ExitNode          *string // "" clears
	AdvertiseExitNode *bool
	AdvertiseRoutes   []netip.Prefix // with SetRoutes
	SetRoutes         bool
	AcceptRoutes      *bool
	RunSSH            *bool // Tailscale SSH (tailscale up --ssh)
	AcceptDNS         *bool // the tailnet's DNS (--accept-dns)
}

// ParseRoutes checks the routes of a change: canonical prefixes, no default route (that is
// AdvertiseExitNode), no loopback, link-local, multicast or unspecified prefix, no repeat.
func ParseRoutes(list []string) ([]netip.Prefix, error) {
	if len(list) > MaxRoutes {
		return nil, ErrBadRoute
	}
	out := make([]netip.Prefix, 0, len(list))
	for _, t := range list {
		p, err := netip.ParsePrefix(t)
		if err != nil || p != p.Masked() || p.Bits() == 0 || slices.Contains(out, p) {
			return nil, ErrBadRoute
		}
		a := p.Addr()
		if a.IsLoopback() || a.IsMulticast() || a.IsLinkLocalUnicast() || a.IsUnspecified() || a.Zone() != "" {
			return nil, ErrBadRoute
		}
		out = append(out, p)
	}
	return out, nil
}

// maskedPrefs is the PATCH body: only these six masks are ever sent (brief N-15g 3; TS-UI adds
// RunSSH and CorpDNS).
type maskedPrefs struct {
	WantRunning        bool     `json:",omitempty"`
	WantRunningSet     bool     `json:",omitempty"`
	ExitNodeID         string   `json:",omitempty"`
	ExitNodeIDSet      bool     `json:",omitempty"`
	AdvertiseRoutes    []string `json:",omitempty"`
	AdvertiseRoutesSet bool     `json:",omitempty"`
	RouteAll           bool     `json:",omitempty"`
	RouteAllSet        bool     `json:",omitempty"`
	RunSSH             bool     `json:",omitempty"`
	RunSSHSet          bool     `json:",omitempty"`
	CorpDNS            bool     `json:",omitempty"`
	CorpDNSSet         bool     `json:",omitempty"`
}

// masked builds the PATCH body of c over the current status st (exit node offered, the routes
// kept when only one of routes and exit node is changed).
func (c Change) masked(st Status) (maskedPrefs, error) {
	var m maskedPrefs
	if c.ExitNode != nil {
		if *c.ExitNode != "" && !slices.ContainsFunc(st.ExitOptions, func(o ExitOption) bool { return o.ID == *c.ExitNode }) {
			return m, ErrBadExitNode
		}
		m.ExitNodeID, m.ExitNodeIDSet = *c.ExitNode, true
	}
	if c.AcceptRoutes != nil {
		m.RouteAll, m.RouteAllSet = *c.AcceptRoutes, true
	}
	if c.RunSSH != nil {
		m.RunSSH, m.RunSSHSet = *c.RunSSH, true
	}
	if c.AcceptDNS != nil {
		m.CorpDNS, m.CorpDNSSet = *c.AcceptDNS, true
	}
	if c.SetRoutes || c.AdvertiseExitNode != nil {
		routes, exit := currentRoutes(st.Prefs)
		if c.SetRoutes {
			routes = c.AdvertiseRoutes
		}
		if c.AdvertiseExitNode != nil {
			exit = *c.AdvertiseExitNode
		}
		m.AdvertiseRoutes, m.AdvertiseRoutesSet = routeTexts(routes, exit), true
	}
	return m, nil
}

func currentRoutes(p *PrefsView) ([]netip.Prefix, bool) {
	if p == nil {
		return nil, false
	}
	var out []netip.Prefix
	for _, t := range p.AdvertiseRoutes {
		if pf, err := netip.ParsePrefix(t); err == nil {
			out = append(out, pf)
		}
	}
	return out, p.AdvertiseExitNode
}

func routeTexts(routes []netip.Prefix, exit bool) []string {
	out := make([]string, 0, len(routes)+2)
	for _, p := range routes {
		out = append(out, p.String())
	}
	if exit {
		out = append(out, exitV4.String(), exitV6.String())
	}
	return out
}

// Apply reads the status and prefs, checks c against them and sends one masked change. Changing
// routes needs the prefs: without them nothing is sent.
func (c *Client) Apply(ctx context.Context, ch Change, now time.Time) error {
	st, err := c.Read(ctx, now, false)
	if err != nil {
		return err
	}
	if (ch.SetRoutes || ch.AdvertiseExitNode != nil) && st.Prefs == nil {
		return ErrRefused
	}
	m, err := ch.masked(st)
	if err != nil {
		return err
	}
	if !m.WantRunningSet && !m.ExitNodeIDSet && !m.AdvertiseRoutesSet && !m.RouteAllSet && !m.RunSSHSet && !m.CorpDNSSet {
		return nil
	}
	return c.send(ctx, m)
}

func (c *Client) send(ctx context.Context, m maskedPrefs) error {
	body, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return c.patch(ctx, body)
}

// SetRunning connects (true) or disconnects; connecting a node that needs a login also asks
// for the login link.
func (c *Client) SetRunning(ctx context.Context, on bool, now time.Time) error {
	if err := c.send(ctx, maskedPrefs{WantRunning: on, WantRunningSet: true}); err != nil {
		return err
	}
	if !on {
		return nil
	}
	st, err := c.Read(ctx, now, false)
	if err == nil && st.State == StateNeedsLogin {
		return c.LoginInteractive(ctx)
	}
	return nil
}

// Auth keys (TS-UI; Python's tailscale up --auth-key): "tskey-" and Tailscale's key alphabet,
// bounded. The key is sent once to tailscaled's start call and kept nowhere.
const (
	authKeyMin = 16
	authKeyMax = 200
)

// ErrBadAuthKey refuses a text that is not a Tailscale auth key.
var ErrBadAuthKey = errors.New("tailscale: auth_key: not a Tailscale auth key")

// ValidAuthKey checks the form: tskey-..., letters, digits and '-', 16..200 bytes.
func ValidAuthKey(k string) bool {
	if len(k) < authKeyMin || len(k) > authKeyMax || !strings.HasPrefix(k, "tskey-") {
		return false
	}
	for _, c := range []byte(k) {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// startOptions is ipn.Options as LocalAPI's start takes it: no UpdatePrefs (the prefs stay).
type startOptions struct {
	AuthKey string
}

// LoginAuthKey logs the node in with an auth key: start with the key, then running on. The key
// is in one request body only; it is not logged, kept or answered.
func (c *Client) LoginAuthKey(ctx context.Context, key string) error {
	if !ValidAuthKey(key) {
		return ErrBadAuthKey
	}
	body, err := json.Marshal(startOptions{AuthKey: key}) // #nosec G117 -- the key goes to tailscaled's local socket only, the purpose of the call
	if err != nil {
		return err
	}
	_, err = c.call(ctx, http.MethodPost, "start", body, WriteTimeout, maxSmall)
	clear(body)
	if err != nil {
		return err
	}
	return c.send(ctx, maskedPrefs{WantRunning: true, WantRunningSet: true})
}
