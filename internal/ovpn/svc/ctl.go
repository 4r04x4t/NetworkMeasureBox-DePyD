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

	"nmb/internal/wg/ctlproto"
)

// The control socket (same one-line JSON form as nmb-wg's).
const (
	SocketPath = "/run/nmb-ovpn/ctl.sock"
	MgmtSocket = "/run/nmb-ovpn/mgmt.sock"
	ioBound    = 2 * time.Second
)

// Server answers control calls from the allowed peer uids (SO_PEERCRED: nmbd and root).
type Server struct {
	Listener *net.UnixListener
	PeerUIDs []uint32
	Svc      *Service
}

// Listen opens the socket (0666: SO_PEERCRED is the gate).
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
	if !ok || !slices.Contains(s.PeerUIDs, uid) {
		s.Svc.log(peercred.Refusal("ovpn_peer_refused", c, peercred.ProcComm))
		return
	}
	_ = c.SetDeadline(s.Svc.Clock.Wall().Add(ioBound))
	line, err := bufio.NewReaderSize(c, ctlproto.RequestMax+1).ReadSlice('\n')
	rep := Reply{Code: "invalid"}
	if err == nil {
		if r, ok := ctlproto.Decode(line); ok {
			rep = s.Svc.Call(ctx, r)
		}
	}
	_ = c.SetDeadline(s.Svc.Clock.Wall().Add(ioBound)) // a start may take a few seconds
	b, _ := json.Marshal(rep)
	_, _ = c.Write(append(b, '\n'))
}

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
