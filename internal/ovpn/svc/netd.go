//go:build !router

package svc

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"time"

	"nmb/internal/ovpn"
)

// NetdSocket is nmb-netd's socket; nmb-ovpn's uid may send it its two verbs and nothing else.
const NetdSocket = "/run/nmb-netd/netd.sock"

// The verbs (netdsvc.OpOVPNSet, OpOVPNClear; a test keeps the forms equal).
const (
	OpOVPNSet   = "ovpn.set"
	OpOVPNClear = "ovpn.clear"
)

// NetdRequest is what netd is told while the server runs: the port and protocol to open, the
// ranges to forward and masquerade, and whether the owner lets the clients reach the LAN.
type NetdRequest struct {
	Op      string       `json:"op"`
	Port    uint16       `json:"port,omitempty"`
	Proto   string       `json:"proto,omitempty"`
	Subnet4 netip.Prefix `json:"subnet4,omitzero"`
	Subnet6 netip.Prefix `json:"subnet6,omitzero"`
	LAN     bool         `json:"lan,omitempty"`
}

// Forwarding is netd's answer about the VPN's rules (unreachable/refused when it gave none).
type Forwarding struct {
	State      string `json:"state"`
	Forwarding bool   `json:"forwarding"`
}

// Netd is the network daemon as nmb-ovpn sees it.
type Netd interface {
	Report(ctx context.Context, r NetdRequest) Forwarding
}

// NetdSocketClient talks to netd over its socket.
type NetdSocketClient struct{ Path string }

const (
	netdReplyMax = 4096
	netdBound    = 12 * time.Second
)

// Report sends one request and reads netd's answer.
func (n NetdSocketClient) Report(ctx context.Context, r NetdRequest) Forwarding {
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", n.Path)
	if err != nil {
		return Forwarding{State: "unreachable"}
	}
	defer func() { _ = c.Close() }()
	if dl, ok := ctx.Deadline(); ok {
		_ = c.SetDeadline(dl)
	}
	b, _ := json.Marshal(r)
	if _, err := c.Write(append(b, '\n')); err != nil {
		return Forwarding{State: "unreachable"}
	}
	line, err := bufio.NewReaderSize(c, netdReplyMax+1).ReadSlice('\n')
	if err != nil {
		return Forwarding{State: "unreachable"}
	}
	var a struct {
		Refused    string `json:"refused"`
		Code       string `json:"reason"`
		Forwarding bool   `json:"forwarding"`
		VPN        *struct {
			State string `json:"state"`
		} `json:"ovpn"`
	}
	if json.Unmarshal(line, &a) != nil || a.Refused != "" || (a.Code != "" && a.VPN == nil) {
		return Forwarding{State: "refused"}
	}
	if a.VPN == nil {
		return Forwarding{State: "off", Forwarding: a.Forwarding}
	}
	return Forwarding{State: a.VPN.State, Forwarding: a.Forwarding}
}

// report tells netd the server's state (set nil: cleared); mu held.
func (s *Service) report(ctx context.Context, set *ovpn.Settings) {
	if s.Netd == nil {
		return
	}
	c, cancel := s.Clock.WithTimeout(ctx, netdBound)
	defer cancel()
	r := NetdRequest{Op: OpOVPNClear}
	if set != nil {
		r = NetdRequest{Op: OpOVPNSet, Port: set.Port, Proto: set.Proto, Subnet4: set.Subnet4,
			Subnet6: set.Subnet6, LAN: set.LANAccess}
	}
	s.fwd = s.Netd.Report(c, r)
}
