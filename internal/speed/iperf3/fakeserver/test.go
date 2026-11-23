package fakeserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"

	"nmb/internal/speed/iperf3/proto"
)

// test is one client's test on the fake.
type test struct {
	s       *Server
	ctrl    net.Conn
	sc      Script
	seen    Seen
	cookie  proto.Cookie
	want    chan int
	conns   chan net.Conn
	streams []net.Conn
	mu      sync.Mutex
	wantSet bool
}

func newTest(s *Server, c net.Conn, sc Script) *test {
	return &test{s: s, ctrl: c, sc: sc, want: make(chan int, 1), conns: make(chan net.Conn, 256)}
}

func (t *test) run() error {
	defer t.setWant(0)
	if t.sc.Busy {
		return t.state(proto.AccessDenied)
	}
	if _, err := io.ReadFull(t.ctrl, t.cookie[:]); err != nil {
		return fmt.Errorf("cookie: %w", err)
	}
	t.seen.CookieOK = t.cookie.Valid()
	if err := t.act(AtCookie); err != nil {
		return err
	}
	if err := t.params(); err != nil {
		return err
	}
	if err := t.act(AtAfterParams); err != nil {
		return err
	}
	if err := t.openStreams(); err != nil {
		return err
	}
	return t.running()
}

func (t *test) params() error {
	if err := t.state(proto.ParamExchange); err != nil {
		return err
	}
	body, err := proto.ReadFrame(t.ctrl, proto.MaxParamsFrame)
	if err != nil {
		return fmt.Errorf("params: %w", err)
	}
	t.seen.ParamsRaw = body
	if err := json.Unmarshal(body, &t.seen.Params); err != nil {
		return fmt.Errorf("params: %w", err)
	}
	return nil
}

func (t *test) openStreams() error {
	if err := t.state(proto.CreateStreams); err != nil {
		return err
	}
	n := t.seen.Params.Parallel
	t.s.moved.Store(0)
	t.setWant(n)
	for range n {
		c, ok := <-t.conns
		if !ok {
			return errors.New("streams: fewer than the parallel count")
		}
		t.streams = append(t.streams, c)
	}
	if t.seen.Params.Reverse {
		t.preload()
	}
	if err := t.act(AtStreams); err != nil {
		return err
	}
	if err := t.state(proto.TestStart); err != nil {
		return err
	}
	return t.state(proto.TestRunning)
}

// running moves the data until the client's TEST_END, then the results and the end.
func (t *test) running() error {
	done := make(chan struct{})
	var wg sync.WaitGroup
	t.seen.Received = make([]uint64, len(t.streams))
	for i, c := range t.streams {
		wg.Add(1)
		go func() {
			defer wg.Done()
			t.moveData(c, i, done)
		}()
	}
	err := t.act(AtRunning)
	if err == nil {
		err = t.expect(proto.TestEnd)
	}
	if err == nil && t.seen.Params.Reverse {
		t.send(t.sc.TailBytes)
	}
	close(done)
	if err != nil {
		t.closeAll()
		wg.Wait()
		return err
	}
	if err := t.results(); err != nil {
		t.closeAll()
		wg.Wait()
		return err
	}
	t.closeStreams()
	wg.Wait()
	return nil
}

// moveData sends DownBytes on a download stream, or counts what an upload stream receives.
func (t *test) moveData(c net.Conn, i int, done <-chan struct{}) {
	if t.seen.Params.Reverse {
		<-done
		return
	}
	buf := make([]byte, 64<<10)
	for {
		n, err := c.Read(buf)
		t.mu.Lock()
		t.seen.Received[i] += uint64(n) // #nosec G115 -- n is never negative
		t.mu.Unlock()
		t.s.moved.Add(uint64(n)) // #nosec G115 -- n is never negative
		if err != nil {
			return
		}
	}
}

// preload writes a download's payload before TEST_START (upstream sends it after
// TEST_RUNNING): the bytes then wait in the client's socket buffers when its window opens, so a
// test on the fake clock sees them inside the window whatever the real scheduling.
func (t *test) preload() { t.send(t.sc.DownBytes) }

// send writes n bytes on every stream.
func (t *test) send(n int) {
	block := make([]byte, 16<<10)
	for _, c := range t.streams {
		for sent := 0; sent < n; sent += len(block) {
			if _, err := c.Write(block[:min(len(block), n-sent)]); err != nil {
				return
			}
		}
	}
}

func (t *test) results() error {
	if err := t.act(AtResults); err != nil {
		return err
	}
	if err := t.state(proto.ExchangeResults); err != nil {
		return err
	}
	body, err := proto.ReadFrame(t.ctrl, 1<<20)
	if err != nil {
		return fmt.Errorf("client results: %w", err)
	}
	t.seen.ClientResults = body
	if err := t.sendResults(); err != nil {
		return err
	}
	if err := t.act(AtEnd); err != nil {
		return err
	}
	if err := t.state(proto.DisplayResults); err != nil {
		return err
	}
	if err := t.expect(proto.IperfDone); err != nil {
		return err
	}
	t.afterDone()
	return nil
}

// afterDone sends a download's AfterDone bytes, tells the test, and holds the streams open
// while KeepOpen is.
func (t *test) afterDone() {
	if !t.seen.Params.Reverse {
		return
	}
	t.send(t.sc.AfterDone)
	if t.sc.DoneSent != nil {
		close(t.sc.DoneSent)
	}
	if t.sc.KeepOpen != nil {
		<-t.sc.KeepOpen
	}
}

func (t *test) sendResults() error {
	switch {
	case t.sc.RawFrame != nil:
		return proto.WriteFrame(t.ctrl, t.sc.RawFrame)
	case t.sc.FrameLen != 0:
		_, err := t.ctrl.Write(putInt32(int32(t.sc.FrameLen))) // #nosec G115 -- a test's chosen header
		return err
	}
	body, err := proto.EncodeResults(t.ownResults())
	if err != nil {
		return err
	}
	return proto.WriteFrame(t.ctrl, body)
}

// ownResults are an upstream server's results: per stream the bytes it received (upload) or
// sent (download), the times 0..duration, retransmits -1 as receiver.
func (t *test) ownResults() proto.Results {
	p := t.seen.Params
	r := proto.Results{CPUTotal: 1.5, CPUUser: 0.5, CPUSystem: 1, SenderHasRetransmits: -1}
	if p.Reverse {
		r.SenderHasRetransmits, r.CongestionUsed = 1, "cubic"
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for i, id := range proto.StreamIDs(len(t.streams)) {
		sr := proto.StreamResult{ID: id, Retransmits: -1, EndTime: float64(p.Time), HasTimes: true}
		if p.Reverse {
			sr.Bytes, sr.Retransmits = uint64(t.sc.DownBytes), 2 // #nosec G115 -- a test's chosen count
		} else {
			sr.Bytes = t.seen.Received[i]
		}
		r.Streams = append(r.Streams, sr)
	}
	if t.sc.Results != nil {
		t.sc.Results(&r)
	}
	t.seen.Reported = t.seen.Reported[:0]
	for _, s := range r.Streams {
		t.seen.Reported = append(t.seen.Reported, s.Bytes)
	}
	return r
}

// act does the script's deviation when its phase is now.
func (t *test) act(at string) error {
	a := t.sc.Act
	if a == nil || a.At != at {
		return nil
	}
	var b []byte
	switch {
	case a.Error != nil:
		b = append([]byte{proto.ServerError.Byte()}, putInt32(*a.Error)...)
		if a.Errno != nil {
			b = append(b, putInt32(*a.Errno)...)
		}
	case a.State != nil:
		b = []byte{a.State.Byte()}
	case a.RawByte != nil:
		b = []byte{*a.RawByte}
	}
	if len(b) > 0 {
		if _, err := t.ctrl.Write(b); err != nil {
			return err
		}
	}
	if a.Hold {
		if a.Holding != nil {
			close(a.Holding)
		}
		_, _ = io.Copy(io.Discard, t.ctrl) // until the client closes
	}
	return errScripted
}

func (t *test) state(s proto.State) error { return proto.WriteState(t.ctrl, s) }

func (t *test) expect(want proto.State) error {
	got, err := proto.ReadState(t.ctrl)
	if err != nil {
		return fmt.Errorf("waiting for %v: %w", want, err)
	}
	if got != want {
		return fmt.Errorf("got %v, want %v", got, want)
	}
	return nil
}

func (t *test) setWant(n int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.wantSet {
		t.wantSet = true
		t.want <- n
	}
}

// acceptStreams accepts the test's data connections on the listener: each must send the
// test's cookie first; a wrong one gets ACCESS_DENIED on that stream, as upstream answers it.
func (t *test) acceptStreams() {
	defer close(t.conns)
	n := <-t.want
	for got := 0; got < n; {
		c, err := t.s.ln.Accept()
		if err != nil {
			return
		}
		t.s.accepted.Add(1)
		var ck proto.Cookie
		if _, err := io.ReadFull(c, ck[:]); err != nil || ck != t.cookie {
			_ = proto.WriteState(c, proto.AccessDenied)
			_ = c.Close()
			continue
		}
		t.conns <- c
		got++
	}
}

func (t *test) closeStreams() {
	for _, c := range t.streams {
		_ = c.Close()
	}
}

func (t *test) closeAll() {
	t.closeStreams()
	_ = t.ctrl.Close()
}
