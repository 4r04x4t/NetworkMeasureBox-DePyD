//go:build !router

package svc

import (
	"context"
	"encoding/json"
	"net/netip"
	"slices"
	"strings"

	"nmb/platform/linux/wgnl"
)

// Change is a settings change from the page or the CLI (brief N-13 4.1 "Settings change"):
// every field is given; an empty subnet_ipv6 switches IPv6 in the tunnel off.
type Change struct {
	Port           uint16   `json:"port"`
	Subnet4        string   `json:"subnet"`
	Subnet6        string   `json:"subnet_ipv6"`
	DNS            []string `json:"dns"`
	PublicEndpoint string   `json:"public_endpoint"`
}

// reservedPorts are NMB's own servers' and the owner's access ports (brief N-13 5; netd
// refuses the same list).
var reservedPorts = []uint16{22, 53, 67, 68, 546, 547, 5201, 8080}

// Codes of a change.
const (
	CodePeersExist = "peers_exist"
	CodeInvalid    = "invalid"
	CodePort       = "port_reserved"
)

// settingsOf checks a change whole and gives the new settings.
func (c Change) settingsOf(old Settings) (Settings, string) {
	set := old
	set.Port, set.PublicEndpoint, set.DNS = c.Port, strings.TrimSpace(c.PublicEndpoint), []netip.Addr{}
	if slices.Contains(reservedPorts, c.Port) {
		return old, CodePort
	}
	var err error
	if set.Subnet4, err = netip.ParsePrefix(strings.TrimSpace(c.Subnet4)); err != nil {
		return old, CodeInvalid
	}
	set.Subnet6 = netip.Prefix{}
	if v := strings.TrimSpace(c.Subnet6); v != "" {
		if set.Subnet6, err = netip.ParsePrefix(v); err != nil {
			return old, CodeInvalid
		}
	}
	for _, d := range c.DNS {
		a, err := netip.ParseAddr(strings.TrimSpace(d))
		if err != nil {
			return old, CodeInvalid
		}
		set.DNS = append(set.DNS, a)
	}
	if set.Check() != nil {
		return old, CodeInvalid
	}
	return set, ""
}

// SetSettings applies a change (F-04e wg.save). A new range while any peer exists is refused
// (4.1: issued profiles would stop working). A running server takes a new port in place and a
// new range by making its link again (it has no peers then); a failed apply puts the previous
// settings back. DNS and the endpoint only change profiles made afterwards.
func (s *Service) SetSettings(ctx context.Context, c Change) (bool, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.Store.Settings()
	set, code := c.settingsOf(old)
	if code == "" {
		code = s.rangesFree(set, old)
	}
	if code != "" {
		return false, code
	}
	if s.Store.SaveSettings(set) != nil {
		return false, "save_failed"
	}
	if s.Kernel == nil {
		return true, ""
	}
	idx, err := s.find(ctx)
	if err != nil || idx == 0 {
		return true, ""
	}
	defer s.report(ctx, true)
	ranges := set.Subnet4 != old.Subnet4 || set.Subnet6 != old.Subnet6
	if !ranges && set.Port == old.Port {
		return true, ""
	}
	if code := s.reapply(ctx, idx, set, ranges); code != "" {
		s.rollback(ctx, old, ranges)
		return false, code
	}
	return true, ""
}

// rangesFree refuses new ranges while any peer exists (4.1).
func (s *Service) rangesFree(set, old Settings) string {
	if set.Subnet4 == old.Subnet4 && set.Subnet6 == old.Subnet6 {
		return ""
	}
	peers, err := s.Store.Peers()
	if err != nil {
		return "register_invalid"
	}
	if len(peers) > 0 {
		return CodePeersExist
	}
	return ""
}

// rollback puts the previous settings back after a failed apply.
func (s *Service) rollback(ctx context.Context, old Settings, ranges bool) {
	_ = s.Store.SaveSettings(old)
	idx, err := s.find(ctx)
	switch {
	case err != nil:
	case idx == 0 || ranges:
		_ = s.restart(ctx, idx)
	default:
		_ = s.reapply(ctx, idx, old, false)
	}
}

// reapply sets the new port in place, or makes the link again for new ranges.
func (s *Service) reapply(ctx context.Context, idx int32, set Settings, ranges bool) string {
	if ranges {
		return s.restart(ctx, idx)
	}
	c, cancel := s.call(ctx)
	defer cancel()
	port := set.Port
	if err := s.Kernel.Configure(c, idx, wgnl.Config{ListenPort: &port}); err != nil {
		return Code(err)
	}
	d, err := s.Kernel.Device(c, idx)
	if err != nil {
		return Code(err)
	}
	if d.ListenPort != port {
		return "readback_mismatch"
	}
	return ""
}

// restart deletes the link (when there is one) and starts from the stored settings.
func (s *Service) restart(ctx context.Context, idx int32) string {
	if idx != 0 {
		c, cancel := s.call(ctx)
		err := s.Kernel.Delete(c, idx)
		cancel()
		if err != nil {
			return Code(err)
		}
	}
	code := s.start(ctx)
	s.failed = code
	return code
}

// changeOf reads a change from the control request.
func changeOf(raw json.RawMessage) (Change, bool) {
	var c Change
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.DisallowUnknownFields()
	if len(raw) == 0 || d.Decode(&c) != nil || d.More() || len(c.DNS) > 4 {
		return Change{}, false
	}
	return c, true
}
