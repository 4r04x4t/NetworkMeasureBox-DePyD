//go:build !router

package svc

import (
	"encoding/json"
	"net/netip"
	"os"

	"nmb/internal/ovpn"
)

// LANFile is nmb-netd's published LAN (absvc.LANFile; a test keeps them equal): it exists while
// router mode runs and nmb-adblock's forwarder serves, OpenVPN's segment included (N-14b).
const LANFile = "/run/nmb-netd/lan.json"

const lanFileMax = 4096

// DNS sources of the status.
const (
	DNSList = "list" // the settings' resolvers are pushed
	DNSBox  = "box"  // the box's tunnel address: nmb-adblock serves the clients
)

// ForwarderFile reports whether path holds a published LAN with a usable address.
func ForwarderFile(path string) func() bool {
	return func() bool {
		f, err := os.Open(path) // #nosec G304 -- a fixed path of netd's runtime folder
		if err != nil {
			return false
		}
		defer func() { _ = f.Close() }()
		b := make([]byte, lanFileMax+1)
		n, _ := f.Read(b)
		var l struct {
			Addr string `json:"addr"`
		}
		if n > lanFileMax || json.Unmarshal(b[:n], &l) != nil {
			return false
		}
		p, err := netip.ParsePrefix(l.Addr)
		return err == nil && p.Addr().Is4()
	}
}

// pushedDNS is what the clients are told: the box's tunnel address while the forwarder serves
// (owner Q6), else the settings' list.
func (s *Service) pushedDNS(set ovpn.Settings) ([]netip.Addr, string) {
	if s.Forwarder != nil && s.Forwarder() {
		return []netip.Addr{set.Subnet4.Masked().Addr().Next()}, DNSBox
	}
	return set.DNS, DNSList
}
