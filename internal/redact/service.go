package redact

import (
	"io"
	"slices"
	"sync"
)

// Service is the in-process scrub service (5.2, step 1: every component in one nmbd). It holds
// the needles of every setting and the sets the holders of 4.1 point 5 register; it never
// answers, writes or logs a value. An export opens a Session, refused with needles_incomplete
// until every holder of the build's holders.json has registered.
type Service struct {
	mu       sync.Mutex
	settings Needles
	sets     map[string]Needles
	expected []string
	taken    map[string]bool
	ready    chan struct{}
	opts     []Option
}

// NewService returns a service that waits for the holders named (spec/redact/holders.json of
// the build).
func NewService(holders []string, opts ...Option) *Service {
	s := &Service{sets: map[string]Needles{}, expected: slices.Clone(holders),
		taken: map[string]bool{}, ready: make(chan struct{}), opts: opts}
	s.checkReady()
	return s
}

// SetSettings replaces the needles of the settings (the store's snapshot, defaults excluded).
func (s *Service) SetSettings(n Needles) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settings = slices.Clone(n)
}

// Registrar is one holder's handle: a holder can set only its own set.
type Registrar struct {
	svc    *Service
	holder string
}

// Registrar returns the handle of a holder of the list, once; a second call, or a holder that
// is not on the list, is refused with code invalid.
func (s *Service) Registrar(holder string) (*Registrar, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.Contains(s.expected, holder) || s.taken[holder] {
		return nil, newError(CodeInvalid, "holder")
	}
	s.taken[holder] = true
	return &Registrar{svc: s, holder: holder}, nil
}

// Register replaces the holder's set (an empty set is a registration too). The answer is the
// number of needles, never a value.
func (r *Registrar) Register(n Needles) int {
	s := r.svc
	s.mu.Lock()
	defer s.mu.Unlock()
	set := make(Needles, len(n))
	for i, x := range n {
		x.Key = r.holder
		set[i] = x
	}
	s.sets[r.holder] = set
	s.checkReady()
	return len(set)
}

// checkReady closes ready once every holder has registered; the caller holds mu (or s is new).
func (s *Service) checkReady() {
	select {
	case <-s.ready:
		return
	default:
	}
	for _, h := range s.expected {
		if _, ok := s.sets[h]; !ok {
			return
		}
	}
	close(s.ready)
}

// Ready is closed once every holder has registered since the service's start.
func (s *Service) Ready() <-chan struct{} { return s.ready }

// Session is one export: a Writer with its own window and MAC numbering, so a bundle written in
// parts is scrubbed as one text.
type Session struct{ *Writer }

// Open starts an export of a profile to dst with run-time needles added.
func (s *Service) Open(p Profile, run Needles, dst io.Writer) (*Session, error) {
	select {
	case <-s.ready:
	default:
		return nil, newError(CodeNeedlesIncomplete, "")
	}
	s.mu.Lock()
	all := slices.Clone(s.settings)
	for _, h := range s.expected {
		all = append(all, s.sets[h]...)
	}
	s.mu.Unlock()
	sc, err := BuildScrubber(p, append(all, run...), s.opts...)
	if err != nil {
		return nil, err
	}
	return &Session{NewWriter(dst, sc)}, nil
}
