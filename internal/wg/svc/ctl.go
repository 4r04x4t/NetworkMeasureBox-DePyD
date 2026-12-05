//go:build !router

package svc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"nmb/internal/ipc/peercred"
	"os"
	"slices"
	"syscall"
	"time"

	"nmb/internal/clock"
	"nmb/internal/wg/ctlproto"
)

// The control socket (F-04c: the path under the service's runtime folder).
const (
	SocketPath = ctlproto.SocketPath
	ioBound    = 2 * time.Second
)

// Server answers control calls from the allowed peer uids (SO_PEERCRED: nmbd and root).
type Server struct {
	Listener *net.UnixListener
	PeerUIDs []uint32
	// BotUIDs may send BotVerbs only (nmb-bot's /vpn: brief N-13 4.10).
	BotUIDs []uint32
	Svc     *Service
	Clock   clock.Clock // socket deadlines (wall time); nil: the service's
}

// Listen opens the socket (0666: SO_PEERCRED is the gate, as nmb-netd's).
func Listen(path string) (*net.UnixListener, error) {
	_ = os.Remove(path) // a stale socket in the service's own runtime folder
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o666); err != nil { // #nosec G302 -- SO_PEERCRED is the gate
		_ = ln.Close()
		return nil, err
	}
	return ln, nil
}

// Serve accepts until ctx ends; one call at a time.
func (s *Server) Serve(ctx context.Context) error {
	stop := context.AfterFunc(ctx, func() { _ = s.Listener.Close() })
	defer stop()
	for {
		c, err := s.Listener.AcceptUnix()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			continue
		}
		s.handle(ctx, c)
	}
}

func (s *Server) handle(ctx context.Context, c *net.UnixConn) {
	defer func() { _ = c.Close() }()
	uid, ok := peerUID(c)
	peer, botPeer := ok && slices.Contains(s.PeerUIDs, uid), ok && slices.Contains(s.BotUIDs, uid)
	if !peer && !botPeer {
		s.Svc.log(peercred.Refusal("wg_peer_refused", c, peercred.ProcComm))
		return
	}
	clk := s.Clock
	if clk == nil {
		clk = s.Svc.Clock
	}
	_ = c.SetDeadline(clk.Wall().Add(ioBound))
	line, err := bufio.NewReaderSize(c, ctlproto.RequestMax+1).ReadSlice('\n')
	rep := Reply{Code: "invalid"}
	if err == nil {
		if r, ok := ctlproto.Decode(line); ok && (peer || slices.Contains(BotVerbs, r.Verb)) {
			rep = s.Svc.Call(ctx, r)
		}
	}
	_ = c.SetDeadline(clk.Wall().Add(ioBound)) // a change may take a few seconds
	b, _ := json.Marshal(rep)                  // plain types
	_, _ = c.Write(append(b, '\n'))
}

// BotVerbs are the verbs nmb-bot's uid may send: the status, a device added (its profile goes
// to the owner's private chat once) and a device revoked. No start, stop or settings change.
var BotVerbs = []string{"status", "peer.add", "peer.delete"}

func peerUID(c *net.UnixConn) (uint32, bool) {
	raw, err := c.SyscallConn()
	if err != nil {
		return 0, false
	}
	var cred *syscall.Ucred
	var cerr error
	if err := raw.Control(func(fd uintptr) {
		cred, cerr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED) // #nosec G115 -- a descriptor
	}); err != nil || cerr != nil || cred == nil {
		return 0, false
	}
	return cred.Uid, true
}
