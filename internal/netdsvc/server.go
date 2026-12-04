//go:build !router

package netdsvc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"strings"
	"syscall"
	"time"

	"nmb/internal/clock"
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
	// OVPNUIDs may send the OpenVPN verbs and nothing else (nmb-ovpn).
	OVPNUIDs []uint32
	OVPN     func(ctx context.Context, r OVPNRequest) OVPNReply // nil: the OpenVPN verbs are refused
	// Wifi reads the Wi-Fi state (the read-only verb "wifi"); nil: refused.
	Wifi func(ctx context.Context) WifiStatus
	// Net runs the network settings verbs (net.get, net.set, net.confirm); nil: refused.
	Net func(ctx context.Context, r NetRequest) NetReply
	// Station runs the Wi-Fi station verbs (wifi.scan, wifi.connect, wifi.disconnect); nil: refused.
	Station func(ctx context.Context, r WifiRequest) WifiReply
	// Forward sets the port forwards (firewall.forward.set); nil: refused.
	Forward func(ctx context.Context, r ForwardRequest) ForwardReply
	// Flood keeps the page's flood settings (firewall.flood.set); nil: refused.
	Flood func(ctx context.Context, r FloodRequest) FloodReply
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
	peer, vpnPeer := ok && slices.Contains(s.PeerUIDs, uid), ok && slices.Contains(s.VPNUIDs, uid)
	ovpnPeer := ok && slices.Contains(s.OVPNUIDs, uid)
	if !peer && !vpnPeer && !ovpnPeer {
		if s.Logf != nil {
			s.Logf("netd_peer_refused")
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
	case ovpnPeer || (uid == 0 && strings.HasPrefix(opOf(line), "ovpn.")):
		b = s.ovpnVerb(line) // nmb-ovpn's uid gets nothing but its own verbs
		_ = c.SetDeadline(s.Clock.Wall().Add(ioBound))
	case vpnPeer || (uid == 0 && strings.HasPrefix(opOf(line), "vpn.")):
		b = s.vpnVerb(line) // nmb-wg's uid gets nothing but its own verbs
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
	case strings.HasPrefix(opOf(line), "log."):
		b = s.logVerb(line)
	case strings.HasPrefix(opOf(line), "wifi."):
		b = s.wifiOpVerb(line)
		_ = c.SetDeadline(s.Clock.Wall().Add(ioBound))
	default:
		b = s.mode(line)
		_ = c.SetDeadline(s.Clock.Wall().Add(ioBound))
	}
	_, _ = c.Write(append(b, '\n'))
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
	c, err := dial(ctx)
	if err != nil {
		return Status{}, err
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(clk.Wall().Add(ioBound))
	if _, err := c.Write([]byte(opStatus + "\n")); err != nil {
		return Status{}, err
	}
	line, err := bufio.NewReaderSize(c, responseMax+1).ReadSlice('\n')
	if err != nil {
		return Status{}, err
	}
	var st struct {
		Status
		Refused string `json:"refused"`
	}
	if err := json.Unmarshal(line, &st); err != nil {
		return Status{}, err
	}
	if st.Refused != "" {
		return Status{}, ErrRefused
	}
	return st.Status, nil
}
