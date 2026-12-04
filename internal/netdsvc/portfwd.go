//go:build !router

package netdsvc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"os"
	"time"

	"nmb/internal/clock"
	"nmb/internal/netd/firewall"
	"nmb/internal/statefile/strictjson"
)

// Port forwarding (package GAPS item 4): nmbd's owner-only page sends the whole list with
// firewall.forward.set; netd checks it against router mode, the LAN plan and the box's own
// ports, keeps it in ForwardsFile and steps the firewall. No UPnP: nothing else adds a forward.
const (
	OpForwardSet = "firewall.forward.set"
	ForwardsFile = "/var/lib/nmb-netd/port_forwards.json"
	fwdBound     = 10 * time.Second
	fwdFileMax   = 8 << 10
)

// Codes of the verb besides the firewall's (invalid, port_in_use, duplicate, not_in_lan,
// too_many).
const (
	CodeNotRouter = "not_router"
	CodeNoLAN     = "no_lan"
	CodeSave      = "save_failed"
)

// ForwardRequest is the whole list.
type ForwardRequest struct {
	Op    string                 `json:"op"`
	Rules []firewall.PortForward `json:"rules"`
}

// ForwardReply answers the verb: Index is the refused rule (-1: none).
type ForwardReply struct {
	Applied bool   `json:"applied"`
	Code    string `json:"reason,omitempty"`
	Index   int    `json:"index"`
	Active  int    `json:"active"`
}

type fwdCall struct {
	req   ForwardRequest
	reply chan ForwardReply
}

func (l *Loop) fwdCalls() chan fwdCall {
	l.fwdOnce.Do(func() { l.fwdCh = make(chan fwdCall) })
	return l.fwdCh
}

// ForwardCall hands a request to the loop and waits for the step after it.
func (l *Loop) ForwardCall(ctx context.Context, r ForwardRequest) ForwardReply {
	c := fwdCall{req: r, reply: make(chan ForwardReply, 1)}
	select {
	case l.fwdCalls() <- c:
	case <-ctx.Done():
		return ForwardReply{Code: CodeBusy, Index: -1}
	}
	select {
	case a := <-c.reply:
		return a
	case <-ctx.Done():
		return ForwardReply{Code: CodeBusy, Index: -1}
	}
}

// lanPrefix is router mode's LAN plan (invalid: none).
func (l *Loop) lanPrefix() netip.Prefix {
	if l.LAN != nil {
		return l.LAN()
	}
	if l.Mode == nil || l.Mode.ap.plan == nil {
		return netip.Prefix{}
	}
	cfg, err := l.Mode.ap.plan()
	if err != nil {
		return netip.Prefix{}
	}
	return cfg.Addr
}

// forward runs a request inside Run. An empty list is always taken; a list needs router mode
// and the LAN plan.
func (l *Loop) forward(ctx context.Context, c fwdCall) {
	if l.Firewall == nil {
		c.reply <- ForwardReply{Code: CodeUnsupported, Index: -1}
		return
	}
	st := l.Firewall.Status()
	if len(c.req.Rules) > 0 {
		lan := l.lanPrefix()
		vpnPort := uint16(0)
		if st.VPN != nil {
			vpnPort = st.VPN.Port
		}
		switch i, code := firewall.CheckForwards(c.req.Rules, lan, vpnPort); {
		case st.Router == nil:
			c.reply <- ForwardReply{Code: CodeNotRouter, Index: -1}
			return
		case !lan.IsValid():
			c.reply <- ForwardReply{Code: CodeNoLAN, Index: -1}
			return
		case code != "":
			c.reply <- ForwardReply{Code: code, Index: i}
			return
		}
	}
	if !l.Firewall.SetForwards(c.req.Rules) {
		c.reply <- ForwardReply{Code: "invalid", Index: -1}
		return
	}
	saved := l.saveForwards(c.req.Rules)
	if s := l.Kernel.Current(); s != nil {
		l.step(ctx, s)
	}
	st = l.Firewall.Status()
	r := ForwardReply{Applied: len(c.req.Rules) == 0 || (st.State == firewall.StateVerified && st.PortForwards == len(c.req.Rules)),
		Index: -1, Active: st.PortForwards}
	if !saved {
		r.Code = CodeSave
	}
	c.reply <- r
}

func (l *Loop) saveForwards(fs []firewall.PortForward) bool {
	if l.ForwardsFile == "" {
		return true
	}
	if fs == nil {
		fs = []firewall.PortForward{}
	}
	b, _ := json.Marshal(fs) // plain types
	tmp := l.ForwardsFile + ".tmp"
	if os.WriteFile(tmp, b, 0o600) != nil {
		return false
	}
	return os.Rename(tmp, l.ForwardsFile) == nil
}

// loadForwards takes the kept list at start; a file that does not read or check is ignored
// (the owner sees no forwards and sets them again).
func (l *Loop) loadForwards() {
	if l.ForwardsFile == "" || l.Firewall == nil {
		return
	}
	b := readSmallMax(l.ForwardsFile, fwdFileMax)
	var fs []firewall.PortForward
	if len(b) == 0 || strictjson.Check(b, strictjson.DefaultDepth) != nil || json.Unmarshal(b, &fs) != nil || !l.Firewall.SetForwards(fs) {
		if len(b) > 0 {
			l.log("netd_port_forwards_unreadable")
		}
	}
}

func readSmallMax(p string, n int64) []byte {
	f, err := os.Open(p) // #nosec G304 -- netd's own state file
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, n+1))
	if err != nil || int64(len(b)) > n {
		return nil
	}
	return b
}

// forwardVerb reads one strict ForwardRequest line.
func (s *Server) forwardVerb(line []byte) []byte {
	var r ForwardRequest
	d := json.NewDecoder(bytes.NewReader(line))
	d.DisallowUnknownFields()
	if s.Forward == nil || strictjson.Check(line, strictjson.DefaultDepth) != nil || d.Decode(&r) != nil || d.More() || r.Op != OpForwardSet || len(r.Rules) > firewall.MaxForwards {
		return []byte(`{"refused":"bad_request"}`)
	}
	ctx, cancel := s.Clock.WithTimeout(context.Background(), fwdBound)
	defer cancel()
	b, _ := json.Marshal(s.Forward(ctx, r)) // plain types
	return b
}

// CallForward sends firewall.forward.set and reads netd's answer.
func CallForward(ctx context.Context, dial Dial, clk clock.Clock, r ForwardRequest) (ForwardReply, error) {
	r.Op = OpForwardSet
	c, err := dial(ctx)
	if err != nil {
		return ForwardReply{}, err
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(clk.Wall().Add(fwdBound + ioBound))
	b, err := json.Marshal(r)
	if err != nil || len(b) > requestMax {
		return ForwardReply{}, errors.New("netd: request too large")
	}
	if _, err := c.Write(append(b, '\n')); err != nil {
		return ForwardReply{}, err
	}
	line, err := bufio.NewReaderSize(c, responseMax+1).ReadSlice('\n')
	if err != nil {
		return ForwardReply{}, err
	}
	var a struct {
		ForwardReply
		Refused string `json:"refused"`
	}
	if err := json.Unmarshal(line, &a); err != nil {
		return ForwardReply{}, err
	}
	if a.Refused != "" {
		return ForwardReply{}, ErrRefused
	}
	return a.ForwardReply, nil
}
