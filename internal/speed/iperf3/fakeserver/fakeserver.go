// Package fakeserver is a scripted iPerf3 server for the tests of the iPerf3 client and engine
// (brief M-09 8.3): it speaks the control protocol on a loopback listener and can answer busy,
// refuse with a SERVER_ERROR as each upstream version sends it, close in any phase, send an
// unknown state byte, hold a phase, and report chosen results. It counts every accepted
// connection (T-35). It is test code kept in a package of its own so that the client's and the
// engine's tests share it, as net/http/httptest; nothing in the product imports it.
package fakeserver

import (
	"encoding/binary"
	"errors"
	"net"
	"sync"
	"sync/atomic"

	"nmb/internal/speed/iperf3/proto"
)

// Phase names where a script acts (the client's phases of brief M-09 3.1 point 10).
const (
	AtCookie      = "cookie"
	AtAfterParams = "after_params"
	AtStreams     = "streams"
	AtRunning     = "running"
	AtResults     = "results"
	AtEnd         = "end"
)

// Act is what the server does at a phase instead of going on.
type Act struct {
	At      string
	Close   bool          // close the control connection
	Hold    bool          // send nothing more (the client's deadline must end it)
	Holding chan struct{} // closed when the hold begins (nil: not told)
	State   *proto.State  // send this state byte (e.g. an unknown one, or SERVER_TERMINATE)
	Error   *int32        // send SERVER_ERROR with this number
	Errno   *int32        // and this errno (nil: close after the number, as 3.16-3.18 do)
	RawByte *byte         // send this raw byte as a state
}

// Script is one test's behaviour.
type Script struct {
	Busy      bool // answer ACCESS_DENIED at once, read nothing (an upstream server with a test)
	Act       *Act // a deviation at one phase
	DownBytes int  // payload per stream in a download, then idle until TEST_END
	TailBytes int  // payload per stream a download sends after TEST_END (in flight at the end)
	// AfterDone: payload per stream a download sends after IPERF_DONE, before it closes the
	// streams; DoneSent is closed once it is written; with KeepOpen the streams then stay open
	// until KeepOpen is closed (a server slow to close).
	AfterDone int
	DoneSent  chan struct{}
	KeepOpen  chan struct{}
	Results   func(r *proto.Results)
	RawFrame  []byte // send this as the server's result frame instead
	FrameLen  uint32 // with RawFrame nil and FrameLen set: a header claiming this length
}

// Seen is what the server saw of one test.
type Seen struct {
	Params        proto.Params
	ParamsRaw     []byte
	ClientResults []byte
	Received      []uint64 // per stream, upload: what the fake read
	Reported      []uint64 // per stream: the bytes the fake's results claimed
	CookieOK      bool
}

// Server is the fake.
type Server struct {
	ln       net.Listener
	scripts  chan Script
	accepted atomic.Int64
	moved    atomic.Uint64 // bytes the current test read on its upload streams
	mu       sync.Mutex
	seen     []Seen
	changed  chan struct{}
	wg       sync.WaitGroup
	errs     []error
}

// Start listens on a loopback port. Each test the client starts takes the next script from
// Push; with none queued the server answers as a normal upstream server.
func Start() (*Server, error) { return StartOn("127.0.0.1:0") }

// StartOn listens on the given loopback address (a test of several ports of one range).
func StartOn(addr string) (*Server, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	s := &Server{ln: ln, scripts: make(chan Script, 16), changed: make(chan struct{})}
	s.wg.Add(1)
	go s.serve()
	return s, nil
}

// Addr is host:port of the listener.
func (s *Server) Addr() string { return s.ln.Addr().String() }

// Port is the listener's port.
func (s *Server) Port() uint16 { return uint16(s.ln.Addr().(*net.TCPAddr).Port) } // #nosec G115 -- a TCP port

// Push queues a script for the next test.
func (s *Server) Push(sc Script) { s.scripts <- sc }

// Moved is the payload the current test has read on its upload streams so far (a new test's
// first stream starts it at 0).
func (s *Server) Moved() uint64 { return s.moved.Load() }

// Accepted is the number of connections accepted so far (control and data).
func (s *Server) Accepted() int64 { return s.accepted.Load() }

// Seen waits until n tests have ended on the fake and returns what each showed. A test that
// ends later than its client cannot be read before; the caller's real deadline bounds the wait.
func (s *Server) Seen(n int) []Seen {
	for {
		s.mu.Lock()
		if len(s.seen) >= n {
			defer s.mu.Unlock()
			return append([]Seen(nil), s.seen...)
		}
		ch := s.changed
		s.mu.Unlock()
		<-ch
	}
}

// Errors are the protocol errors the fake saw in the client.
func (s *Server) Errors() []error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]error(nil), s.errs...)
}

// Close stops the listener and waits for every test to end.
func (s *Server) Close() {
	_ = s.ln.Close()
	s.wg.Wait()
}

func (s *Server) serve() {
	defer s.wg.Done()
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.accepted.Add(1)
		sc := s.next()
		t := newTest(s, c, sc)
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer t.closeAll()
			if err := t.run(); err != nil && !errors.Is(err, errScripted) {
				s.note(err)
			}
			s.record(t.seen)
		}()
		if !sc.Busy {
			t.acceptStreams()
		}
	}
}

func (s *Server) next() Script {
	select {
	case sc := <-s.scripts:
		return sc
	default:
		return Script{DownBytes: 1 << 20}
	}
}

func (s *Server) note(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.errs = append(s.errs, err)
}

func (s *Server) record(v Seen) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seen = append(s.seen, v)
	close(s.changed)
	s.changed = make(chan struct{})
}

// errScripted ends a test where its script says so.
var errScripted = errors.New("fakeserver: scripted end")

func putInt32(v int32) []byte {
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, uint32(v)) // #nosec G115 -- a signed int32 on the wire
	return b
}
