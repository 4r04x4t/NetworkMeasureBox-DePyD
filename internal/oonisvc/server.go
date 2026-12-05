//go:build !router

package oonisvc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"nmb/internal/ipc/peercred"
	"time"

	"nmb/internal/clock"
	"nmb/internal/obs/logsock"
	"nmb/internal/ooni"
)

// readBound is how long a peer may take to send its request or read the answer.
const readBound = 5 * time.Second

// Server answers on a listener.
type Server struct {
	Listener *net.UnixListener
	PeerUID  uint32 // the only uid served (nmbd's user)
	Program  *Program
	Runner   *Runner
	Clock    clock.Clock
	Logf     func(code string)
}

// Serve accepts until ctx ends or the listener fails.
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
	if uid, ok := logsock.PeerUID(c); !ok || uid != s.PeerUID {
		s.Logf(peercred.Refusal("ooni_svc_peer_refused", c, peercred.ProcComm))
		return // no answer to a stranger
	}
	_ = c.SetReadDeadline(s.Clock.Wall().Add(readBound))
	line, err := bufio.NewReaderSize(c, requestMax+1).ReadSlice('\n')
	req, perr := ParseRequest(line)
	if err != nil || perr != nil {
		s.Logf("ooni_svc_request_refused")
		s.answer(c, Response{Refused: "bad_request"})
		return
	}
	s.answer(c, s.do(ctx, req))
}

func (s *Server) do(ctx context.Context, req Request) Response {
	switch req.Op {
	case OpPrepare:
		if !s.Program.Prepare(ctx) {
			return Response{Refused: "busy"}
		}
	case OpRun:
		id, refused := s.Runner.Begin(ctx, req)
		if refused != "" {
			s.Logf("ooni_svc_run_refused_" + refused)
			return Response{Refused: refused}
		}
		s.Logf("ooni_svc_run_started")
		return s.status(Response{RunID: id})
	case OpRemove:
		s.Runner.Stop()
		if !s.Program.Remove() {
			return Response{Refused: "busy"}
		}
		s.Logf("ooni_svc_removed")
	}
	return s.status(Response{})
}

func (s *Server) status(r Response) Response {
	r.Program, r.Failure = s.Program.State()
	r.Version = ooni.PinnedVersion
	r.Running, r.Last = s.Runner.State()
	return r
}

func (s *Server) answer(c *net.UnixConn, r Response) {
	b, _ := json.Marshal(r) // plain types
	_ = c.SetWriteDeadline(s.Clock.Wall().Add(readBound))
	_, _ = c.Write(append(b, '\n'))
}
