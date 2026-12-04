//go:build !router

package ooklasvc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"sync"
	"syscall"
	"time"

	"nmb/internal/clock"
	"nmb/internal/speed/ookla"
)

// readBound is how long a peer may take to send its request.
const readBound = 5 * time.Second

// Runner is one program run (ookla.Local.Run).
type Runner func(ctx context.Context, iface string, serverID uint32) ookla.Output

// Server answers on a listener.
type Server struct {
	Listener *net.UnixListener
	PeerUID  uint32 // the only uid served (nmbd's user)
	Run      Runner
	Clock    clock.Clock
	Logf     func(code string)
	// Servers is one run of the program's server list (ookla.Local.Servers); nil: refused.
	Servers Runner0
	busy    sync.Mutex
	list    listCache
}

// Runner0 is a run without arguments (ookla.Local.Servers).
type Runner0 func(ctx context.Context) ookla.Output

func (s *Server) log(code string) {
	if s.Logf != nil {
		s.Logf(code)
	}
}

// Serve accepts until ctx ends or the listener fails; one run at a time, others are refused busy.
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
		go s.handle(ctx, c)
	}
}

func (s *Server) handle(ctx context.Context, c *net.UnixConn) {
	defer func() { _ = c.Close() }()
	if uid, ok := peerUID(c); !ok || uid != s.PeerUID {
		s.log("ookla_svc_peer_refused")
		return // no answer to a stranger
	}
	_ = c.SetReadDeadline(s.Clock.Wall().Add(readBound))
	line, err := bufio.NewReaderSize(c, requestMax+1).ReadSlice('\n')
	if err != nil || len(line) > requestMax {
		s.answer(c, Response{Refused: "bad_request"})
		return
	}
	req, err := ParseRequest(line)
	if err != nil {
		s.log("ookla_svc_request_refused")
		s.answer(c, Response{Refused: "bad_request"})
		return
	}
	if req.Op == opServers {
		s.answer(c, s.serverList(ctx))
		return
	}
	if !s.busy.TryLock() {
		s.answer(c, Response{Refused: "busy"})
		return
	}
	defer s.busy.Unlock()
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go watchClose(c, cancel) // the daemon's cancel closes the connection: the run is killed
	out := s.Run(rctx, req.Iface, req.ServerID)
	s.answer(c, Response{Output: &out})
}

// watchClose cancels when the peer closes its side (a cancelled test).
func watchClose(c *net.UnixConn, cancel context.CancelFunc) {
	_ = c.SetReadDeadline(time.Time{})
	var b [1]byte
	_, _ = c.Read(b[:])
	cancel()
}

func (s *Server) answer(c *net.UnixConn, r Response) {
	b, _ := json.Marshal(r) // plain types
	_ = c.SetWriteDeadline(s.Clock.Wall().Add(readBound))
	_, _ = c.Write(append(b, '\n'))
}

// peerUID is the connected peer's uid (SO_PEERCRED).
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
