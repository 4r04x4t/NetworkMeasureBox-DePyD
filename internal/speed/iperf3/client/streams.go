package client

import (
	"context"
	"errors"
	"math/rand/v2"
	"net"
	"sync"
	"sync/atomic"
)

// stream is one data connection with its one buffer.
type stream struct {
	s       *session
	conn    net.Conn
	sender  bool
	buf     []byte
	bytes   atomic.Uint64
	retrans atomic.Uint64
	early   atomic.Bool // the stream ended with an error before the client stopped it
}

// seedSize is ChaCha8's seed (math/rand/v2).
const seedSize = 32

// newStream makes a stream's buffer: a sender's block is filled once with random bytes from a
// ChaCha8 stream seeded from the kernel (REQ-NH-0009; one block per stream as upstream, decision
// D3 of the M-09a notes), a receiver's buffer is RecvBuffer bytes.
func newStream(s *session, c net.Conn) (*stream, error) {
	st := &stream{s: s, conn: c, sender: !s.cfg.Reverse}
	if !st.sender {
		st.buf = make([]byte, s.cfg.RecvBuffer)
		return st, nil
	}
	var seed [seedSize]byte
	if err := s.deps.Random(seed[:]); err != nil {
		return nil, err
	}
	st.buf = make([]byte, s.cfg.BlockSize)
	_, _ = rand.NewChaCha8(seed).Read(st.buf) // ChaCha8.Read never fails
	return st, nil
}

// startStreams starts one goroutine per stream.
func (s *session) startStreams(ctx context.Context) {
	stopping := &s.stopping
	for _, st := range s.snapshot() {
		s.workers.Add(1)
		if !st.sender {
			s.receivers.Add(1)
		}
		go func() {
			defer s.workers.Done()
			if st.sender {
				st.send(ctx, stopping)
				return
			}
			defer s.receivers.Done()
			st.receive(stopping)
		}()
	}
}

// send writes the block until the client stops or the connection fails.
func (st *stream) send(ctx context.Context, stopping *atomic.Bool) {
	for !stopping.Load() && ctx.Err() == nil {
		n, err := st.conn.Write(st.buf)
		st.bytes.Add(uint64(n)) // #nosec G115 -- n is never negative
		st.s.account(n, st.sender)
		if err != nil {
			st.early.Store(!stopping.Load())
			return
		}
	}
}

// receive reads until the server closes the stream (after the results) or the client closes it.
func (st *stream) receive(stopping *atomic.Bool) {
	for {
		n, err := st.conn.Read(st.buf)
		st.bytes.Add(uint64(n)) // #nosec G115 -- n is never negative
		st.s.account(n, st.sender)
		if err != nil {
			st.early.Store(!stopping.Load())
			return
		}
	}
}

// stopSenders ends the running window: senders stop after their current write.
func (s *session) stopSenders() { s.stopping.Store(true) }

// streamFailed reports a stream that ended with an error inside the window.
func (s *session) streamFailed() error {
	for _, st := range s.snapshot() {
		if st.early.Load() {
			return errors.New("a data stream ended before the test did")
		}
	}
	return nil
}

func (s *session) received() uint64 {
	var n uint64
	for _, st := range s.snapshot() {
		if !st.sender {
			n += st.bytes.Load()
		}
	}
	return n
}

// sampler reads TCP_INFO of the sending streams every second (brief M-09 3.2 "Sampling").
type sampler struct {
	mu   sync.Mutex
	got  Samples
	done chan struct{}
	wg   sync.WaitGroup
}

func (s *session) startSampler(ctx context.Context) *sampler {
	sm := &sampler{done: make(chan struct{})}
	if s.cfg.Reverse {
		return sm
	}
	t := s.clk.NewTicker(sampleEvery)
	sm.wg.Add(1)
	go func() {
		defer sm.wg.Done()
		defer t.Stop()
		for {
			select {
			case <-t.C():
				sm.sample(s, false)
			case <-ctx.Done():
				return
			case <-sm.done:
				return
			}
		}
	}()
	return sm
}

// sample reads every sending stream once; last (at the window's end) also takes the retransmit
// counts. Every reading, the last one included, adds its RTT: a window whose 1-s ticks were all
// missed (a 1-s test ends with its first tick, a loaded box can be late) still has one.
func (sm *sampler) sample(s *session, last bool) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	for _, st := range s.snapshot() {
		if !st.sender {
			continue
		}
		ti, ok := s.deps.TCPInfo(st.conn)
		if !ok {
			continue
		}
		sm.got.Known = true
		sm.got.MaxCwndB = max(sm.got.MaxCwndB, uint64(ti.SndCwnd)*uint64(ti.SndMSS))
		if last {
			st.retrans.Store(uint64(ti.TotalRetrans))
			sm.got.Retransmits += uint64(ti.TotalRetrans)
		}
		if ti.RTT > 0 {
			sm.got.RTTSum += ti.RTT
			sm.got.RTTCount++
		}
	}
}

// finish stops the sampler and takes the last reading (the retransmits of the whole window).
func (sm *sampler) finish(s *session) Samples {
	close(sm.done)
	sm.wg.Wait()
	if s.cfg.Reverse {
		return Samples{}
	}
	sm.sample(s, true)
	sm.mu.Lock()
	defer sm.mu.Unlock()
	return sm.got
}
