//go:build !router

package netdsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"net/netip"
	"time"

	"nmb/internal/netd/firewall"
)

// Verbs of the WireGuard server's inputs (brief N-13 4.9), accepted from nmb-wg and root only.
// vpnBound is the time a VPN verb may take: one step with its apply and verify.
const vpnBound = 10 * time.Second

const (
	OpVPNSet   = "vpn.set"
	OpVPNClear = "vpn.clear"
)

// VPNRequest is nmb-wg's report: its port and ranges while its link exists, or none.
type VPNRequest struct {
	Op      string       `json:"op"`
	Port    uint16       `json:"port,omitempty"`
	Subnet4 netip.Prefix `json:"subnet4,omitzero"`
	Subnet6 netip.Prefix `json:"subnet6,omitzero"`
}

// VPNReply is the firewall's VPN status after the step the request caused.
type VPNReply struct {
	Applied    bool                `json:"applied"`
	Code       string              `json:"reason,omitempty"`
	VPN        *firewall.VPNStatus `json:"vpn,omitempty"`
	Forwarding bool                `json:"forwarding"`
}

type vpnCall struct {
	req   VPNRequest
	reply chan VPNReply
}

// VPNCall hands a request to the loop and waits for the step after it.
func (l *Loop) VPNCall(ctx context.Context, r VPNRequest) VPNReply {
	c := vpnCall{req: r, reply: make(chan VPNReply, 1)}
	select {
	case l.vpnCalls() <- c:
	case <-ctx.Done():
		return VPNReply{Code: CodeBusy}
	}
	select {
	case a := <-c.reply:
		return a
	case <-ctx.Done():
		return VPNReply{Code: CodeBusy}
	}
}

func (l *Loop) vpnCalls() chan vpnCall {
	l.vpnOnce.Do(func() { l.vpnCh = make(chan vpnCall) })
	return l.vpnCh
}

// vpn applies a request inside Run, steps at once and answers with the result.
func (l *Loop) vpn(ctx context.Context, c vpnCall) {
	if l.Firewall == nil {
		c.reply <- VPNReply{Code: CodeUnsupported}
		return
	}
	var v *firewall.VPN
	if c.req.Op == OpVPNSet {
		v = &firewall.VPN{Port: c.req.Port, Subnet4: c.req.Subnet4, Subnet6: c.req.Subnet6}
	}
	if !l.Firewall.SetVPN(v) {
		c.reply <- VPNReply{Code: "invalid"}
		return
	}
	if s := l.Kernel.Current(); s != nil {
		l.step(ctx, s)
	}
	st := l.Firewall.Status()
	c.reply <- VPNReply{Applied: v == nil || (st.VPN != nil && st.VPN.State == firewall.VPNActive), VPN: st.VPN, Forwarding: st.Forwarding}
}

// vpnVerb reads one strict VPNRequest line.
func (s *Server) vpnVerb(line []byte) []byte {
	var r VPNRequest
	d := json.NewDecoder(bytes.NewReader(line))
	d.DisallowUnknownFields()
	if s.VPN == nil || d.Decode(&r) != nil || d.More() || (r.Op != OpVPNSet && r.Op != OpVPNClear) {
		return []byte(`{"refused":"bad_request"}`)
	}
	ctx, cancel := s.Clock.WithTimeout(context.Background(), vpnBound)
	defer cancel()
	b, _ := json.Marshal(s.VPN(ctx, r)) // plain types
	return b
}

// opOf is the "op" member of a JSON line ("" when it is not one).
func opOf(line []byte) string {
	var o struct {
		Op string `json:"op"`
	}
	_ = json.Unmarshal(line, &o)
	return o.Op
}
