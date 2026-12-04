//go:build !router

package svc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"slices"
	"syscall"
	"time"

	"nmb/internal/iperfsrv/ctlproto"
)

const ctlBound = 2 * time.Second

// Listen opens the control socket (0666: SO_PEERCRED is the gate, as nmb-netd's).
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

// ServeCtl answers control calls from the allowed peer uids (nmbd and root), one at a time,
// until ctx ends.
func ServeCtl(ctx context.Context, ln *net.UnixListener, peers []uint32, v *Service) error {
	stop := context.AfterFunc(ctx, func() { _ = ln.Close() })
	defer stop()
	for {
		c, err := ln.AcceptUnix()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			continue
		}
		handleCtl(c, peers, v)
	}
}

func handleCtl(c *net.UnixConn, peers []uint32, v *Service) {
	defer func() { _ = c.Close() }()
	if uid, ok := peerUID(c); !ok || !slices.Contains(peers, uid) {
		v.log("iperf3_peer_refused_ctl")
		return
	}
	_ = c.SetDeadline(v.Clock.Wall().Add(ctlBound))
	line, err := bufio.NewReaderSize(c, ctlproto.RequestMax+1).ReadSlice('\n')
	rep := ctlproto.Reply{Code: "invalid"}
	if err == nil {
		if r, ok := ctlproto.Decode(line); ok {
			rep = v.Call(r)
		}
	}
	b, _ := json.Marshal(rep) // plain types
	_ = c.SetDeadline(v.Clock.Wall().Add(ctlBound))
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
