package logclient

import (
	"context"
	"errors"
	"sync"

	"nmb/internal/clock"
	"nmb/internal/ipc"
	obslog "nmb/internal/obs/log"
	"nmb/internal/status"
)

// IPCSource reads one component over its own socket (RUN/<comp>/ctl.sock): log.tail and
// status.get, one request at a time on one connection. A broken connection is dialled again at
// the next request; the client checks the server's user before it sends anything (ipc.Dial,
// O-F04-425).
type IPCSource struct {
	Comp   string
	Clock  clock.Clock
	Target ipc.Target
	Specs  []ipc.Spec

	mu sync.Mutex
	cl *ipc.Client
}

// Name is the component code.
func (s *IPCSource) Name() string { return s.Comp }

func (s *IPCSource) client(ctx context.Context) (*ipc.Client, error) {
	if s.cl != nil {
		return s.cl, nil
	}
	cl, err := ipc.Dial(ctx, s.Clock, s.Target, s.Specs)
	if err != nil {
		return nil, err
	}
	s.cl = cl
	return cl, nil
}

// drop forgets a connection after an error, so the next request dials again.
func (s *IPCSource) drop() {
	if s.cl != nil {
		_ = s.cl.Close()
		s.cl = nil
	}
}

// Tail asks log.tail.
func (s *IPCSource) Tail(ctx context.Context, a Args) (obslog.Page, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cl, err := s.client(ctx)
	if err != nil {
		return obslog.Page{}, err
	}
	var p obslog.Page
	if err := cl.Call(ctx, obslog.VerbTail, a, &p); err != nil {
		s.drop()
		return obslog.Page{}, err
	}
	return p, nil
}

// ErrUnknown is the answer when the component's status is unknown: its instance cannot be
// checked, so its records are not read in this round.
var ErrUnknown = errors.New("logclient: the component's status is unknown")

// Instance reads the component's status record (status.get, 2 s) and returns its instance.
func (s *IPCSource) Instance(ctx context.Context) (status.Instance, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cl, err := s.client(ctx)
	if err != nil {
		return status.Instance{}, err
	}
	v := status.Get(ctx, s.Clock, cl, s.Comp)
	if !v.Known {
		s.drop()
		return status.Instance{}, ErrUnknown
	}
	return v.Record.Instance(), nil
}

// Close closes the connection.
func (s *IPCSource) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.drop()
	return nil
}
