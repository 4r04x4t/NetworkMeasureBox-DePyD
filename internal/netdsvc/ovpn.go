//go:build !router

package netdsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"net/netip"

	"nmb/internal/netd/firewall"
)

// Verbs of the OpenVPN server's inputs (brief N-14 4.6, part N-14b), accepted from nmb-ovpn
// and root only (svc.OpOVPNSet, OpOVPNClear; a test keeps the forms equal).
const (
	OpOVPNSet   = "ovpn.set"
	OpOVPNClear = "ovpn.clear"
	ovpnUser    = "nmb-ovpn"
)

// OVPNRequest is nmb-ovpn's report: its port, protocol, ranges and LAN choice while it runs,
// or none.
type OVPNRequest struct {
	Op      string       `json:"op"`
	Port    uint16       `json:"port,omitempty"`
	Proto   string       `json:"proto,omitempty"`
	Subnet4 netip.Prefix `json:"subnet4,omitzero"`
	Subnet6 netip.Prefix `json:"subnet6,omitzero"`
	LAN     bool         `json:"lan,omitempty"`
}

// OVPNReply is the firewall's OpenVPN status after the step the request caused.
type OVPNReply struct {
	Applied    bool                `json:"applied"`
	Code       string              `json:"reason,omitempty"`
	OVPN       *firewall.VPNStatus `json:"ovpn,omitempty"`
	Forwarding bool                `json:"forwarding"`
}

type ovpnCall struct {
	req   OVPNRequest
	reply chan OVPNReply
}

// OVPNCall hands a request to the loop and waits for the step after it.
func (l *Loop) OVPNCall(ctx context.Context, r OVPNRequest) OVPNReply {
	c := ovpnCall{req: r, reply: make(chan OVPNReply, 1)}
	select {
	case l.ovpnCalls() <- c:
	case <-ctx.Done():
		return OVPNReply{Code: CodeBusy}
	}
	select {
	case a := <-c.reply:
		return a
	case <-ctx.Done():
		return OVPNReply{Code: CodeBusy}
	}
}

func (l *Loop) ovpnCalls() chan ovpnCall {
	l.ovpnOnce.Do(func() { l.ovpnCh = make(chan ovpnCall) })
	return l.ovpnCh
}

// ovpn applies a request inside Run, steps at once, publishes the forwarder's segments and
// answers with the result.
func (l *Loop) ovpn(ctx context.Context, c ovpnCall) {
	if l.Firewall == nil {
		c.reply <- OVPNReply{Code: CodeUnsupported}
		return
	}
	var o *firewall.OVPN
	if c.req.Op == OpOVPNSet {
		r := c.req
		o = &firewall.OVPN{Port: r.Port, Proto: r.Proto, Subnet4: r.Subnet4, Subnet6: r.Subnet6, LAN: r.LAN}
	}
	if !l.Firewall.SetOVPN(o) {
		c.reply <- OVPNReply{Code: "invalid"}
		return
	}
	if s := l.Kernel.Current(); s != nil {
		l.step(ctx, s)
	}
	l.publishSegments()
	st := l.Firewall.Status()
	c.reply <- OVPNReply{Applied: o == nil || (st.OVPN != nil && st.OVPN.State == firewall.VPNActive), OVPN: st.OVPN, Forwarding: st.Forwarding}
}

// publishSegments rewrites lan.json when the OpenVPN segment it would hold changed.
func (l *Loop) publishSegments() {
	if l.Mode == nil || l.Mode.ap == nil {
		return
	}
	seg := l.Mode.ap.ovpnSegment()
	if seg == l.ovpnSeg {
		return
	}
	l.ovpnSeg = seg
	l.Mode.ap.publish()
}

// ovpnSegment is the OpenVPN segment the forwarder serves while router mode runs (zero: none).
func (a *applier) ovpnSegment() segment {
	if a.fw == nil || a.k == nil || a.servedLAN() == nil {
		return segment{}
	}
	link, p, ok := a.fw.OVPNSegment(a.k.Current())
	if !ok {
		return segment{}
	}
	return segment{Link: link, Addr: p.String()}
}

// ovpnVerb reads one strict OVPNRequest line.
func (s *Server) ovpnVerb(line []byte) []byte {
	var r OVPNRequest
	d := json.NewDecoder(bytes.NewReader(line))
	d.DisallowUnknownFields()
	if s.OVPN == nil || d.Decode(&r) != nil || d.More() || (r.Op != OpOVPNSet && r.Op != OpOVPNClear) {
		return []byte(`{"refused":"bad_request"}`)
	}
	ctx, cancel := s.Clock.WithTimeout(context.Background(), vpnBound)
	defer cancel()
	b, _ := json.Marshal(s.OVPN(ctx, r)) // plain types
	return b
}
