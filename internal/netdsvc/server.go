//go:build !router

package netdsvc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"nmb/internal/ipc/peercred"
	"slices"
	"strings"
	"syscall"
	"time"

	"nmb/internal/clock"
	"nmb/internal/landev"
	"nmb/internal/obs/svclog"
)

// The socket and its limits.
const (
	SocketPath  = "/run/nmb-netd/netd.sock"
	requestMax  = 4096             // the port forward list (32 rules) and net.set (up to 14 values)
	modeBound   = 30 * time.Second // a switch with its checkpoint and verify
	responseMax = 64 << 10
	ioBound     = 2 * time.Second
	opStatus    = "status"
)

// Server answers "status" to the allowed peer uids (SO_PEERCRED); nothing else is accepted.
type Server struct {
	Listener *net.UnixListener
	PeerUIDs []uint32
	Status   func() Status
	Mode     func(ctx context.Context, r ModeRequest) ModeReply // nil: the mode verbs are refused
	// VPNUIDs may send the VPN verbs and nothing else (nmb-wg); root is in PeerUIDs.
	VPNUIDs []uint32
	VPN     func(ctx context.Context, r VPNRequest) VPNReply // nil: the VPN verbs are refused
	// Iperf3UIDs may send firewall.iperf3.set and nothing else (nmb-iperf3); root and nmbd are
	// in PeerUIDs. Iperf3 keeps the state (nil: refused).
	Iperf3UIDs []uint32
	Iperf3     func(ctx context.Context, r Iperf3Request) Iperf3Reply
	// OVPNUIDs may send the OpenVPN verbs and nothing else (nmb-ovpn).
	OVPNUIDs []uint32
	OVPN     func(ctx context.Context, r OVPNRequest) OVPNReply // nil: the OpenVPN verbs are refused
	// Wifi reads the Wi-Fi state (the read-only verb "wifi"); nil: refused.
	Wifi func(ctx context.Context) WifiStatus
	// Net runs the network settings verbs (net.get, net.set, net.confirm); nil: refused.
	Net func(ctx context.Context, r NetRequest) NetReply
	// DNSTest runs net.dns_test (DNSTester.Run); nil: refused.
	DNSTest func(ctx context.Context) NetReply
	// Station runs the Wi-Fi station verbs (wifi.scan, wifi.connect, wifi.disconnect); nil: refused.
	Station func(ctx context.Context, r WifiRequest) WifiReply
	// Guest runs the guest receiver verbs (guest.go); nil: refused.
	Guest func(ctx context.Context, r WifiRequest) GuestReply
	// Portal runs the captive portal verbs of the guest link (portal.go); nil: refused.
	Portal func(ctx context.Context, r PortalRequest) PortalReply
	// Forward sets the port forwards (firewall.forward.set); nil: refused.
	Forward func(ctx context.Context, r ForwardRequest) ForwardReply
	// Flood keeps the page's flood settings (firewall.flood.set); nil: refused.
	Flood func(ctx context.Context, r FloodRequest) FloodReply
	// LAN lists the LAN's devices and runs the bounded scan (lan.*, package G2); nil: refused.
	LAN   func(ctx context.Context, op string) landev.List
	Clock clock.Clock
	Logf  func(code string)
	// Log is the structured log with its run-time level (log.get, log.level); nil: refused as
	// unsupported.
	Log *svclog.Svc
}

// Serve accepts until ctx ends or the listener fails; one connection at a time is enough for a
// status read and keeps a stranger from piling up goroutines.
func (s *Server) Serve(ctx context.Context) error {
	go func() {
		<-ctx.Done()
		_ = s.Listener.Close()
	}()
	for {
		c, err := s.Listener.AcceptUnix()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return err
		}
		s.handle(c)
	}
}

func (s *Server) handle(c *net.UnixConn) {
	defer func() { _ = c.Close() }()
	uid, ok := peerUID(c)
	g := s.grantOf(uid, ok)
	if !g.any() {
		if s.Logf != nil {
			s.Logf(peercred.Refusal("netd_peer_refused", c, peercred.ProcComm))
		}
		return
	}
	_ = c.SetDeadline(s.Clock.Wall().Add(ioBound))
	line, err := bufio.NewReaderSize(c, requestMax+1).ReadSlice('\n')
	line = bytes.TrimSpace(line)
	var b []byte
	switch {
	case err != nil:
		b = []byte(`{"refused":"bad_request"}`)
	case g.service(line):
		b = s.serviceVerb(line, g) // each service uid: its own verbs only
		_ = c.SetDeadline(s.Clock.Wall().Add(ioBound))
	case string(line) == opStatus:
		b, _ = json.Marshal(s.Status()) // plain types
	case string(line) == opWifi:
		b = s.wifi()
	case opOf(line) == OpFloodSet:
		b = s.floodVerb(line)
		_ = c.SetDeadline(s.Clock.Wall().Add(ioBound))
	case opOf(line) == OpForwardSet:
		b = s.forwardVerb(line)
		_ = c.SetDeadline(s.Clock.Wall().Add(ioBound))
	case strings.HasPrefix(opOf(line), "net."):
		b = s.netVerb(line)
		_ = c.SetDeadline(s.Clock.Wall().Add(ioBound))
	case strings.HasPrefix(opOf(line), "lan."):
		b = s.lanVerb(line)
		_ = c.SetDeadline(s.Clock.Wall().Add(ioBound))
	case strings.HasPrefix(opOf(line), "log."):
		b = s.logVerb(line)
	case strings.HasPrefix(opOf(line), "guest."), strings.HasPrefix(opOf(line), "portal."):
		b = s.guestVerb(line)
		_ = c.SetDeadline(s.Clock.Wall().Add(ioBound))
	case strings.HasPrefix(opOf(line), "wifi."):
		b = s.wifiOpVerb(line)
		_ = c.SetDeadline(s.Clock.Wall().Add(ioBound))
	default:
		b = s.mode(line)
		_ = c.SetDeadline(s.Clock.Wall().Add(ioBound))
	}
	_, _ = c.Write(append(b, '\n'))
}

// grant is what a peer uid may send: everything but the services' verbs (peer: root and
// nmbd), nmb-wg's vpn.* (vpn), nmb-iperf3's firewall.iperf3.set (iperf), nmb-ovpn's ovpn.*
// (ovpn); root sends them all.
type grant struct{ peer, vpn, iperf, ovpn, root bool }

func (s *Server) grantOf(uid uint32, ok bool) grant {
	return grant{peer: ok && slices.Contains(s.PeerUIDs, uid), vpn: ok && slices.Contains(s.VPNUIDs, uid),
		iperf: ok && slices.Contains(s.Iperf3UIDs, uid), ovpn: ok && slices.Contains(s.OVPNUIDs, uid), root: ok && uid == 0}
}

func (g grant) any() bool { return g.peer || g.vpn || g.iperf || g.ovpn }

// service: the line goes to serviceVerb (a service uid's every line, or root's service verb).
func (g grant) service(line []byte) bool {
	op := opOf(line)
	return g.vpn || g.iperf || g.ovpn ||
		(g.root && (strings.HasPrefix(op, "vpn.") || strings.HasPrefix(op, "ovpn.") || op == OpIperf3Set))
}

// serviceVerb runs a service's verb when the caller may send it; anything else is a bad request.
func (s *Server) serviceVerb(line []byte, g grant) []byte {
	op := opOf(line)
	iperf, ovpn, vpn := op == OpIperf3Set, strings.HasPrefix(op, "ovpn."), strings.HasPrefix(op, "vpn.")
	switch {
	case iperf && (g.iperf || g.root):
		return s.iperf3Verb(line)
	case ovpn && (g.ovpn || g.root):
		return s.ovpnVerb(line)
	case vpn && (g.vpn || g.root):
		return s.vpnVerb(line)
	}
	return []byte(`{"refused":"bad_request"}`)
}

// mode runs one mode verb: a strict JSON object of ModeRequest's members.
func (s *Server) mode(line []byte) []byte {
	var r ModeRequest
	d := json.NewDecoder(bytes.NewReader(line))
	d.DisallowUnknownFields()
	if s.Mode == nil || d.Decode(&r) != nil || d.More() || (r.Op != OpModeSet && r.Op != OpModeConfirm) {
		return []byte(`{"refused":"bad_request"}`)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	t := s.Clock.NewTimer(modeBound)
	defer t.Stop()
	go func() {
		select {
		case <-t.C():
			cancel()
		case <-ctx.Done():
		}
	}()
	b, _ := json.Marshal(s.Mode(ctx, r)) // plain types
	return b
}

// peerUID is the connected peer's uid.
func peerUID(c *net.UnixConn) (uint32, bool) {
	raw, err := c.SyscallConn()
	if err != nil {
		return 0, false
	}
	var cred *syscall.Ucred
	var cerr error
	if err := raw.Control(func(fd uintptr) {
		cred, cerr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil || cerr != nil || cred == nil {
		return 0, false
	}
	return cred.Uid, true
}

// Dial opens netd's socket.
type Dial func(ctx context.Context) (net.Conn, error)

// ErrRefused is netd's refusal.
var ErrRefused = errors.New("netd: refused")

// CallMode sends one mode verb and reads netd's answer.
func CallMode(ctx context.Context, dial Dial, clk clock.Clock, r ModeRequest) (ModeReply, error) {
	c, err := dial(ctx)
	if err != nil {
		return ModeReply{}, err
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(clk.Wall().Add(modeBound + ioBound))
	b, err := json.Marshal(r)
	if err != nil || len(b) > requestMax {
		return ModeReply{}, errors.New("netd: request too large")
	}
	if _, err := c.Write(append(b, '\n')); err != nil {
		return ModeReply{}, err
	}
	line, err := bufio.NewReaderSize(c, responseMax+1).ReadSlice('\n')
	if err != nil {
		return ModeReply{}, err
	}
	var a struct {
		ModeReply
		Refused string `json:"refused"`
	}
	if err := json.Unmarshal(line, &a); err != nil {
		return ModeReply{}, err
	}
	if a.Refused != "" {
		return ModeReply{}, ErrRefused
	}
	return a.ModeReply, nil
}

// Read asks netd for its status; the answer is bounded and read before the deadline.
func Read(ctx context.Context, dial Dial, clk clock.Clock) (Status, error) {
	var st Status
	err := exchange(ctx, dial, clk, ioBound, []byte(opStatus), &st)
	return st, err
}
