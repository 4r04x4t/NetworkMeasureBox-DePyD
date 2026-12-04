//go:build !router

package iperfsrv

import (
	"net"
	"sync"
	"sync/atomic"
	"time"

	"nmb/internal/clock"
	"nmb/internal/speed/iperf3/proto"
)

// stream is one data connection and its byte count.
type stream struct {
	c     net.Conn
	id    int
	bytes atomic.Uint64 // moved so far (safe on 32-bit CPUs)
	base  uint64        // moved during the omit period (set once, after it)
}

// mover runs the streams of the running phase.
type mover struct {
	t      *test
	wg     sync.WaitGroup
	omitAt func() bool // stops the omit timer; nil without an omit period
	mu     sync.Mutex
	omitOK bool
}

// move starts one goroutine per stream: the server sends in a reverse test and reads in a
// normal one. Bytes of the omit period are left out of the results, as upstream does.
func (t *test) move(p Plan) *mover {
	m := &mover{t: t}
	t.mu.Lock()
	ss := append([]*stream(nil), t.streams...)
	t.mu.Unlock()
	if p.Omit > 0 {
		m.omitAt = t.clk.AfterFunc(time.Duration(p.Omit)*time.Second, func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			for _, s := range ss {
				s.base = s.bytes.Load()
			}
			m.omitOK = true
		})
	}
	for _, s := range ss {
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			if p.Reverse {
				send(s)
			} else {
				recv(s)
			}
		}()
	}
	return m
}

func send(s *stream) {
	buf := make([]byte, ioBlock) // zeros, as upstream's default payload is not secret either
	for {
		n, err := s.c.Write(buf)
		s.bytes.Add(uint64(n)) // #nosec G115 -- n >= 0
		if err != nil {
			return
		}
	}
}

func recv(s *stream) {
	buf := make([]byte, ioBlock)
	for {
		n, err := s.c.Read(buf)
		s.bytes.Add(uint64(n)) // #nosec G115 -- n >= 0
		if err != nil {
			return
		}
	}
}

// summary is what the streams moved, and the process's CPU share, over the counted time.
type summary struct {
	ids     []int
	bytes   []uint64
	seconds float64 // counted time: the running phase without the omit period
	startS  float64 // seconds from the stream's start where counting began (the omit period)
	cpu     cpuShare
}

// stop ends the movers at TEST_END (a past deadline unblocks every read and write) and sums.
func (m *mover) stop(mt meter) summary {
	end := mt.clk.Mono()
	if m.omitAt != nil {
		m.omitAt()
	}
	m.t.mu.Lock()
	ss := append([]*stream(nil), m.t.streams...)
	m.t.mu.Unlock()
	for _, s := range ss {
		_ = s.c.SetDeadline(mt.clk.Wall())
	}
	m.wg.Wait()
	m.mu.Lock()
	omitted := m.omitOK
	m.mu.Unlock()
	sum := summary{seconds: end.Sub(mt.start).Seconds(), cpu: mt.share(end)}
	for _, s := range ss {
		b := s.bytes.Load()
		if omitted {
			b -= s.base
		}
		sum.ids, sum.bytes = append(sum.ids, s.id), append(sum.bytes, b)
	}
	if omitted {
		sum.startS = mt.omit.Seconds()
		sum.seconds -= sum.startS
	}
	return sum
}

// results is the server's result object: per stream the bytes and the counted time; no
// retransmit count (not read on this side: -1, as a receiving upstream server reports).
func (s summary) results(p Plan) proto.Results {
	r := proto.Results{CPUTotal: s.cpu.total, CPUUser: s.cpu.user, CPUSystem: s.cpu.sys, SenderHasRetransmits: -1}
	if p.Reverse {
		r.SenderHasRetransmits = 0 // this side sent, and does not read its retransmits
	}
	end := s.startS + max(s.seconds, 0)
	for i, id := range s.ids {
		r.Streams = append(r.Streams, proto.StreamResult{ID: id, Bytes: s.bytes[i], Retransmits: -1,
			StartTime: s.startS, EndTime: end, HasTimes: true})
	}
	return r
}

// meter is the start of the running phase.
type meter struct {
	clk   clock.Clock
	start clock.Mono
	omit  time.Duration
	cpu   func() (time.Duration, time.Duration)
	u0    time.Duration
	s0    time.Duration
}

// cpuShare is the process's CPU time over the running phase, in percent of one CPU's time.
type cpuShare struct{ total, user, sys float64 }

func startMeter(clk clock.Clock, omit time.Duration, cpu func() (time.Duration, time.Duration)) meter {
	m := meter{clk: clk, start: clk.Mono(), omit: omit, cpu: cpu}
	if cpu != nil {
		m.u0, m.s0 = cpu()
	}
	return m
}

func (m meter) share(end clock.Mono) cpuShare {
	wall := end.Sub(m.start).Seconds()
	if m.cpu == nil || wall <= 0 {
		return cpuShare{}
	}
	u, s := m.cpu()
	pct := func(d time.Duration) float64 { return min(100, max(0, d.Seconds()/wall*100)) }
	return cpuShare{total: pct(u - m.u0 + s - m.s0), user: pct(u - m.u0), sys: pct(s - m.s0)}
}
