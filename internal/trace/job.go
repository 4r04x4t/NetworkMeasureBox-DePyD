package trace

import (
	"context"
	"errors"
	"sync"

	"nmb/internal/clock"
)

// Run states (the job states of F-04e 4.13).
const (
	StateRunning   = "running"
	StateStopping  = "stopping"
	StateDone      = "done"
	StateFailed    = "failed"
	StateCancelled = "cancelled"
)

// End codes: why a run ended (data; the page translates them).
const (
	EndReached     = "reached"
	EndMaxHops     = "max_hops"
	EndUnreachable = "unreachable"
	EndTimeLimit   = "time_limit"
	EndStopped     = "stopped"
	EndSocket      = "socket"
)

// Errors of Start and Stop.
var (
	ErrBusy       = errors.New("busy")
	ErrNotRunning = errors.New("not_running")
	errClosed     = errors.New("trace: the service is closed")
)

// Snapshot is one run as the answers show it. Address is absent until resolved; FinishedTS and
// End until the run ended.
type Snapshot struct {
	ID         int64  `json:"-"`
	State      string `json:"state"`
	Target     string `json:"target"`
	Address    string `json:"address,omitempty"`
	Method     string `json:"method"`
	MaxHops    int    `json:"max_hops"`
	Family     string `json:"ip_version"`
	Hops       []Hop  `json:"hops"`
	Reached    bool   `json:"reached"`
	End        string `json:"end,omitempty"`
	StartedTS  int64  `json:"started_ts"`
	FinishedTS int64  `json:"finished_ts,omitempty"`
}

// Service runs one trace at a time and keeps the newest.
type Service struct {
	clk     clock.Clock
	open    Opener
	resolve Resolver

	mu     sync.Mutex
	next   int64
	cur    Snapshot
	has    bool
	cancel context.CancelFunc
	done   chan struct{} // closed when the running trace ended; nil when none runs
	closed bool
}

// New makes the service.
func New(clk clock.Clock, open Opener, resolve Resolver) (*Service, error) {
	if clk == nil || open == nil || resolve == nil {
		return nil, errors.New("trace: a clock, an opener and a resolver are needed")
	}
	return &Service{clk: clk, open: open, resolve: resolve}, nil
}

// Start begins r (validated by Check); ErrBusy while another trace runs.
func (s *Service) Start(r Request) (Snapshot, error) {
	if err := r.Check(); err != nil {
		return Snapshot{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.closed:
		return Snapshot{}, errClosed
	case s.done != nil:
		return Snapshot{}, ErrBusy
	}
	s.next++
	s.cur = Snapshot{ID: s.next, State: StateRunning, Target: r.Target, Method: r.Method, MaxHops: r.MaxHops,
		Family: r.Family, Hops: []Hop{}, StartedTS: s.clk.Wall().UnixMilli()}
	s.has = true
	ctx, cancel := s.clk.WithTimeout(context.Background(), RunLimit)
	s.cancel, s.done = cancel, make(chan struct{})
	go s.run(ctx, r, s.cur.ID, s.done)
	return s.copyLocked(), nil
}

// Stop asks the running trace to end.
func (s *Service) Stop() (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done == nil {
		return Snapshot{}, ErrNotRunning
	}
	s.cur.State = StateStopping
	s.cancel()
	return s.copyLocked(), nil
}

// Latest is the newest run (false: none yet).
func (s *Service) Latest() (Snapshot, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.copyLocked(), s.has
}

// Get is run id when it is the newest one.
func (s *Service) Get(id int64) (Snapshot, bool) {
	v, ok := s.Latest()
	return v, ok && v.ID == id
}

// Close stops a running trace, waits for its end and refuses later starts.
func (s *Service) Close() {
	s.mu.Lock()
	s.closed = true
	done := s.done
	if done != nil {
		s.cancel()
	}
	s.mu.Unlock()
	if done != nil {
		<-done
	}
}

func (s *Service) copyLocked() Snapshot {
	v := s.cur
	v.Hops = append([]Hop{}, s.cur.Hops...)
	return v
}

// run is one trace's goroutine.
func (s *Service) run(ctx context.Context, r Request, id int64, done chan struct{}) {
	defer close(done)
	end, reached := s.trace(ctx, r, id)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cancel()
	s.done, s.cancel = nil, nil
	s.cur.FinishedTS, s.cur.Reached = s.clk.Wall().UnixMilli(), reached
	stopped := s.cur.State == StateStopping
	switch {
	case stopped:
		s.cur.State, s.cur.End = StateCancelled, EndStopped
	case end == EndSocket || end == ErrResolve.Error() || end == ErrNoFamily.Error():
		s.cur.State, s.cur.End = StateFailed, end
	default:
		s.cur.State, s.cur.End = StateDone, end
	}
}

// trace resolves, opens the prober and walks; it returns the end code and whether the
// destination answered.
func (s *Service) trace(ctx context.Context, r Request, id int64) (string, bool) {
	rctx, cancel := s.clk.WithTimeout(ctx, resolveLimit)
	dst, err := destination(rctx, s.resolve, r)
	cancel()
	if err != nil {
		return endOf(ctx, err), false
	}
	s.update(id, func(v *Snapshot) { v.Address = dst.String() })
	p, err := s.open(r.Method, dst)
	if err != nil {
		return EndSocket, false
	}
	defer func() { _ = p.Close() }()
	reached, err := walk(ctx, p, dst, r.MaxHops, func(h Hop) { s.update(id, func(v *Snapshot) { v.Hops = append(v.Hops, h) }) })
	if err != nil {
		return endOf(ctx, err), false
	}
	return s.endCode(id, reached), reached
}

// endCode is why a walk that returned without error ended.
func (s *Service) endCode(id int64, reached bool) string {
	if reached {
		return EndReached
	}
	var last Hop
	s.update(id, func(v *Snapshot) {
		if n := len(v.Hops); n > 0 {
			last = v.Hops[n-1]
		}
	})
	if last.Reason == NoteUnreach {
		return EndUnreachable
	}
	return EndMaxHops
}

// endOf maps an error of a run to its end code.
func endOf(ctx context.Context, err error) string {
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return EndTimeLimit
	case ctx.Err() != nil:
		return EndStopped
	case errors.Is(err, ErrResolve), errors.Is(err, ErrNoFamily):
		return err.Error()
	}
	return EndSocket
}

func (s *Service) update(id int64, f func(*Snapshot)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cur.ID == id {
		f(&s.cur)
	}
}
