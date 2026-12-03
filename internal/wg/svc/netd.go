//go:build !router

package svc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"time"
)

// NetdSocket is nmb-netd's socket; nmb-wg's uid may send it the VPN verbs and nothing else.
const NetdSocket = "/run/nmb-netd/netd.sock"

// The verbs (netdsvc.OpVPNSet, OpVPNClear; a test keeps the forms equal).
const (
	opVPNSet   = "vpn.set"
	opVPNClear = "vpn.clear"
)

// vpnRequest is netdsvc.VPNRequest's form.
type vpnRequest struct {
	Op      string       `json:"op"`
	Port    uint16       `json:"port,omitempty"`
	Subnet4 netip.Prefix `json:"subnet4,omitzero"`
	Subnet6 netip.Prefix `json:"subnet6,omitzero"`
}

// Forwarding is what netd reports of the VPN's rules and forwarding (brief N-13 4.9).
type Forwarding struct {
	State       string `json:"state"` // active, no_link, apply_failed, verify_failed, unreachable, refused, off
	Forwarding  bool   `json:"forwarding"`
	Forwarding6 bool   `json:"forwarding6"`
	Reason6     string `json:"reason6,omitempty"`
}

// Netd is the network daemon as nmb-wg sees it (a fake in the unit tests).
type Netd interface {
	Report(ctx context.Context, set *Settings) Forwarding // nil: the link is gone
}

// NetdSocketClient talks to netd over its socket.
type NetdSocketClient struct {
	Path string
}

// netdReplyMax bounds netd's answer.
const netdReplyMax = 4096

// Report sends vpn.set (set != nil) or vpn.clear and reads netd's answer.
func (n NetdSocketClient) Report(ctx context.Context, set *Settings) Forwarding {
	r := vpnRequest{Op: opVPNClear}
	if set != nil {
		r = vpnRequest{Op: opVPNSet, Port: set.Port, Subnet4: set.Subnet4.Masked(), Subnet6: set.Subnet6.Masked()}
		if !set.Subnet6.IsValid() {
			r.Subnet6 = netip.Prefix{}
		}
	}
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
	f, err := parseNetdReply(line)
	if err != nil {
		return Forwarding{State: "refused"}
	}
	return f
}

func parseNetdReply(line []byte) (Forwarding, error) {
	var a struct {
		Applied bool   `json:"applied"`
		Code    string `json:"reason"`
		Refused string `json:"refused"`
		VPN     *struct {
			State       string `json:"state"`
			Forwarding6 bool   `json:"forwarding6"`
			Reason6     string `json:"reason6"`
		} `json:"vpn"`
		Forwarding bool `json:"forwarding"`
	}
	if err := json.Unmarshal(line, &a); err != nil || a.Refused != "" || (a.Code != "" && a.VPN == nil) {
		return Forwarding{}, errors.New("netd refused")
	}
	if a.VPN == nil {
		return Forwarding{State: "off", Forwarding: a.Forwarding}, nil
	}
	return Forwarding{State: a.VPN.State, Forwarding: a.Forwarding, Forwarding6: a.VPN.Forwarding6, Reason6: a.VPN.Reason6}, nil
}

// netdBound is the time netd may take for one report (a firewall step).
const netdBound = 12 * time.Second

// report tells netd the server's state; called with mu held after every change.
func (s *Service) report(ctx context.Context, running bool) {
	if s.Netd == nil {
		return
	}
	c, cancel := s.Clock.WithTimeout(ctx, netdBound)
	defer cancel()
	if !running {
		s.fwd = s.Netd.Report(c, nil)
		return
	}
	set := s.Store.Settings()
	s.fwd = s.Netd.Report(c, &set)
}
