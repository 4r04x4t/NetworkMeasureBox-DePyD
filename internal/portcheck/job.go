package portcheck

import (
	"context"
	"errors"
	"sync"
	"time"

	"nmb/internal/clock"
)

// Run states (the job states of F-04e 4.13, as the traceroute's).
const (
	StateRunning   = "running"
	StateStopping  = "stopping"
	StateDone      = "done"
	StateCancelled = "cancelled"
)

// RunLimit bounds a whole run (eight ports at 6 s each at most).
const RunLimit = 90 * time.Second

// Errors of Start and Stop.
var (
	ErrBusy       = errors.New("busy")
	ErrNotRunning = errors.New("not_running")
	errClosed     = errors.New("portcheck: the service is closed")
)

// Snapshot is one run as the answers show it; Results fill in as the ports are done.
type Snapshot struct {
	ID         int64    `json:"-"`
	State      string   `json:"state"`
	Results    []Result `json:"results"`
	StartedTS  int64    `json:"started_ts"`
	FinishedTS int64    `json:"finished_ts,omitempty"`
}

// Service runs one check at a time and keeps the newest.
type Service struct {
	clk     clock.Clock
	dial    Dialer
	targets []Target

	mu     sync.Mutex
	next   int64
	cur    Snapshot
	has    bool
	cancel context.CancelFunc
	done   chan struct{} // closed when the running check ended; nil when none runs
	closed bool
}

// New makes the service over targets (Targets() in nmbd); the baseline port must be among them.
func New(clk clock.Clock, dial Dialer, targets []Target) (*Service, error) {
	if clk == nil || dial == nil {
		return nil, errors.New("portcheck: a clock and a dialer are needed")
	}
	if baselineIndex(targets) < 0 {
		return nil, errors.New("portcheck: the table has no baseline port")
	}
	return &Service{clk: clk, dial: dial, targets: append([]Target(nil), targets...)}, nil
}

func baselineIndex(ts []Target) int {
	for i, t := range ts {
		if t.Port == BaselinePort {
			return i
		}
	}
	return -1
}

// Start begins a check; ErrBusy while one runs.
func (s *Service) Start() (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.closed:
		return Snapshot{}, errClosed
	case s.done != nil:
		return Snapshot{}, ErrBusy
	}
	s.next++
	s.cur, s.has = Snapshot{ID: s.next, State: StateRunning, Results: []Result{}, StartedTS: s.clk.Wall().UnixMilli()}, true
	ctx, cancel := s.clk.WithTimeout(context.Background(), RunLimit)
	s.cancel, s.done = cancel, make(chan struct{})
	go s.run(ctx, s.cur.ID, s.done)
	return s.copyLocked(), nil
}

// Stop asks the running check to end.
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

// Close stops a running check, waits for its end and refuses later starts.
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
	v.Results = append([]Result{}, s.cur.Results...)
	return v
}

// run measures the baseline first, then the other ports in the table's order; the results come
// in that order. A port not done before the end is left out.
func (s *Service) run(ctx context.Context, id int64, done chan struct{}) {
	defer close(done)
	bi := baselineIndex(s.targets)
	order := append([]int{bi}, func() []int {
		var rest []int
		for i := range s.targets {
			if i != bi {
				rest = append(rest, i)
			}
		}
		return rest
	}()...)
	var baseline int64
	for _, i := range order {
		t := s.targets[i]
		bps, err := probe(ctx, s.clk, s.dial, t)
		if ctx.Err() != nil {
			break
		}
		if i == bi && err == nil {
			baseline = bps
		}
		r := judge(t, bps, err, baseline)
		s.update(id, func(v *Snapshot) { v.Results = append(v.Results, r) })
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cancel()
	s.done, s.cancel = nil, nil
	s.cur.FinishedTS = s.clk.Wall().UnixMilli()
	if s.cur.State == StateStopping {
		s.cur.State = StateCancelled
	} else {
		s.cur.State = StateDone // also at RunLimit: the ports done so far are the result
	}
}

func (s *Service) update(id int64, f func(*Snapshot)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cur.ID == id {
		f(&s.cur)
	}
}
