package remote

import (
	"bytes"
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	obslog "nmb/internal/obs/log"
)

func auditLine(seq int64, action string) []byte {
	return []byte(`{"seq":` + strconv.FormatInt(seq, 10) + `,"ts":1794477600123,"action":"` + action +
		`","actor":"maint:0123456789abcdef","hash":"h` + strconv.FormatInt(seq, 10) + `"}`)
}

// seqOf reads the seq of a received audit message.
func seqOf(t *testing.T, m []byte) int64 {
	t.Helper()
	i := bytes.Index(m, []byte(`{"seq":`))
	if i < 0 {
		return -1
	}
	rest := m[i+len(`{"seq":`):]
	n, err := strconv.ParseInt(string(rest[:bytes.IndexByte(rest, ',')]), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func auditSink(t *testing.T, r *receiver, confirm Confirm, outq func(*conn) (int64, error)) *Sink {
	t.Helper()
	s := New(Options{Clock: newClock(), Target: Target{Kind: KindTCP, Host: "192.0.2.20", Port: 514, IP: true},
		Level: obslog.LevelDebug, Hostname: "box", PID: 900, Dialer: mapDialer{r.addr()}, Confirm: confirm,
		PlainConfirmed: confirmAll, outq: outq, writeTimeout: 1000 * time.Hour})
	t.Cleanup(s.Close)
	return s
}

// T-C03-64 (a) (REQ-PP-0135): records 1..500 with the connection cut after 200 and restored:
// every seq arrives in order with no gap, each MSG the local line byte for byte, and the records
// not acknowledged at the cut are sent again: nothing is acknowledged while the first connection
// lives (its send queue holds every byte), so the second connection starts again at record 1
// (acknowledged mode: written alone cannot see what a cut connection lost, which is B19 (b)'s
// point).
func TestAuditResendAfterCut(t *testing.T) {
	ctx := testCtx(t)
	r := newTCPReceiver(t, nil)
	cut := &cutDialer{to: r.addr(), after: 200}
	outq := func(c *conn) (int64, error) {
		if cut.cut.Load() {
			return 0, nil // the later connections: everything acknowledged
		}
		return c.written(), nil
	}
	s := New(Options{Clock: newClock(), Target: Target{Kind: KindTCP, Host: "192.0.2.20", Port: 514, IP: true},
		Level: obslog.LevelDebug, Hostname: "box", PID: 900, Dialer: cut, Confirm: ConfirmAcked,
		PlainConfirmed: confirmAll, outq: outq, writeTimeout: 1000 * time.Hour})
	defer s.Close()
	for seq := int64(1); seq <= 500; seq++ {
		if err := s.AuditEnqueue(seq, auditLine(seq, "command"), false); err != nil {
			t.Fatalf("seq %d: %v", seq, err)
		}
	}
	clk := s.o.Clock.(interface{ Advance(time.Duration) })
	waitFor(t, ctx, "every record confirmed", func() bool {
		clk.Advance(ackPoll) // the acknowledgement polls and the reconnect backoff run on the clock
		f := s.AuditFacts()
		return f.LastDeliveredSeq != nil && *f.LastDeliveredSeq == 500
	})
	// Acknowledged by the peer's TCP is not yet read by the receiver: wait until it has read
	// record 500 (each connection has its own reader: across connections r.all() is in the
	// readers' order, so the check is per connection).
	conns := readConns(t, ctx, r, 500)
	checkResend(t, conns)
	if len(conns) < 2 || len(conns[0]) != 200 || seqOf(t, conns[1][0]) != 1 {
		t.Fatalf("%d connections with records; the cut one must carry 200 and the next begin at 1 (the 200 unacknowledged records sent again)",
			len(conns))
	}
}

// readConns waits until the receiver has read every connection but the newest to its end and
// the newest up to record last, and returns the connections that carried a record. (The test's
// loop moves the fake clock fast, so a dial's connect limit can end before the loopback connect
// returns: the receiver then accepted a connection the sink never used, which stays empty.)
func readConns(t *testing.T, ctx context.Context, r *receiver, last int64) [][][]byte {
	t.Helper()
	var out [][][]byte
	waitFor(t, ctx, "the last record read", func() bool {
		all, ended := r.perConn()
		out = out[:0]
		for i, c := range all {
			if i < len(all)-1 && !ended[i] {
				return false
			}
			if len(c) > 0 {
				out = append(out, c)
			}
		}
		n := len(out)
		return n > 0 && seqOf(t, out[n-1][len(out[n-1])-1]) == last
	})
	return out
}

// checkResend: each connection carries consecutive records, the first from 1, every later one
// from at most the highest record before it plus one (a resend repeats records, never leaves a
// gap), each MSG the local line byte for byte; record 500 is reached over at least two
// connections.
func checkResend(t *testing.T, conns [][][]byte) {
	t.Helper()
	var high int64
	for i, msgs := range conns {
		for j, m := range msgs {
			seq := seqOf(t, m)
			if j == 0 && (seq < 1 || seq > high+1) || j > 0 && seq != seqOf(t, msgs[j-1])+1 {
				t.Fatalf("connection %d, message %d: seq %d (highest before %d): a gap or a record out of order", i, j, seq, high)
			}
			if !bytes.HasSuffix(m, auditLine(seq, "command")) {
				t.Fatalf("MSG of %d is not the local line", seq)
			}
			high = max(high, seq)
		}
	}
	if high != 500 || len(conns) < 2 {
		t.Errorf("last %d over %d connections", high, len(conns))
	}
}

// T-C03-64 (b): a flood of debug lines on the log path never touches the audit queue; the queue
// refuses only record 1,001, keeps every queued one, and still takes the closing record.
func TestAuditQueueNeverDrops(t *testing.T) {
	s := New(Options{Clock: newClock(), Target: Target{Kind: KindTLS, Host: reservedHost(), Port: PortTLS},
		Level: obslog.LevelDebug, Dialer: failDialer{}})
	defer s.Close()
	for seq := int64(1); seq <= 1000; seq++ {
		if err := s.AuditEnqueue(seq, auditLine(seq, "command"), false); err != nil {
			t.Fatalf("seq %d: %v", seq, err)
		}
	}
	for i := range 10000 {
		s.Offer(line(obslog.LevelDebug, "web", "flood", strconv.Itoa(i), 1))
	}
	if err := s.AuditEnqueue(1001, auditLine(1001, "command"), false); !errors.Is(err, ErrAuditQueueFull) {
		t.Fatalf("record 1,001: %v", err)
	}
	if err := s.AuditEnqueue(1001, auditLine(1001, "maintenance_off"), true); err != nil {
		t.Fatalf("the closing record: %v", err)
	}
	if err := s.AuditEnqueue(1002, auditLine(1002, "command"), false); err == nil {
		t.Fatal("a record after the closing one was taken")
	}
	if f := s.AuditFacts(); f.Queued != 1001 || f.UndeliveredSince == nil || f.LastDeliveredSeq != nil {
		t.Errorf("facts: %+v", f)
	}
}

// T-C03-64 (c), unit tier: with a continuous log stream on the same connection, acknowledged
// confirms each audit record as soon as the peer acknowledged its frame, without a drained socket;
// while the peer acknowledges nothing, written confirms (contract mode) and acknowledged times
// out on the fake clock's 10 s, and undelivered_since stays the oldest record's stamp. The
// netns tier with 200 ms delay and loss (tb.Impair) is not run here (F-06b).
func TestAuditConfirmModes(t *testing.T) {
	ctx := testCtx(t)
	r := newTCPReceiver(t, nil)
	var hold atomic.Int64 // bytes the fake socket reports as not acknowledged
	hold.Store(1 << 40)
	ack := auditSink(t, r, ConfirmAcked, func(c *conn) (int64, error) { return min(hold.Load(), c.written()), nil })
	wr := auditSink(t, r, ConfirmWritten, func(*conn) (int64, error) { return 1 << 40, nil })
	stop := make(chan struct{})
	defer close(stop)
	go func() { // the continuous log stream
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
				ack.Offer(line(obslog.LevelInfo, "web", "stream", strconv.Itoa(i), 1))
				wr.Offer(line(obslog.LevelInfo, "web", "stream", strconv.Itoa(i), 1))
			}
		}
	}()
	for _, s := range []*Sink{ack, wr} {
		if err := s.AuditEnqueue(1, auditLine(1, "check"), false); err != nil {
			t.Fatal(err)
		}
	}
	if d, err := wr.WaitDelivered(ctx, 1); err != nil || d.Seq != 1 {
		t.Fatalf("written mode: %+v %v", d, err)
	}
	clk := ack.o.Clock.(interface{ Advance(time.Duration) })
	waitFor(t, ctx, "the record written", func() bool { return ack.AuditFacts().LastWrittenSeq != nil })
	wctx, cancel := ack.o.Clock.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	go clk.Advance(10 * time.Second)
	if _, err := ack.WaitDelivered(wctx, 1); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("acknowledged mode without acknowledgement: %v", err)
	}
	if f := ack.AuditFacts(); f.UndeliveredSince == nil || f.LastWrittenSeq == nil || f.LastDeliveredSeq != nil {
		t.Fatalf("facts: %+v", f)
	}
	hold.Store(0) // the peer acknowledges everything; the stream keeps the socket busy
	waitFor(t, ctx, "the acknowledgement", func() bool {
		clk.Advance(ackPoll)
		_, err := ack.WaitDelivered(ctxDone(), 1)
		return err == nil
	})
}

// T-C03-64 (d), (f): UDP is never usable for audit records and sends nothing of them; invalid
// records are refused.
func TestAuditRefusals(t *testing.T) {
	u := newUDPReceiver(t)
	s := New(Options{Clock: newClock(), Target: Target{Kind: KindUDP, Host: "192.0.2.30", Port: 514, IP: true},
		Dialer: mapDialer{u.addr()}, PlainConfirmed: confirmAll})
	defer s.Close()
	if err := s.AuditEnqueue(1, auditLine(1, "check"), false); !errors.Is(err, ErrAuditUnconfirmed) || s.AuditFacts().Usable {
		t.Fatalf("UDP: %v usable %v", err, s.AuditFacts().Usable)
	}
	r := newTCPReceiver(t, nil)
	tcp := auditSink(t, r, ConfirmWritten, nil)
	if err := tcp.AuditEnqueue(5, auditLine(5, "check"), false); err != nil {
		t.Fatal(err)
	}
	bad := map[string][]byte{"a gap in seq": auditLine(7, "check"),
		"17 KiB":    []byte(`{"seq":6,"ts":1,"action":"x","pad":"` + strings.Repeat("p", 17<<10) + `"}`),
		"a newline": []byte("{\"seq\":6,\n\"ts\":1,\"action\":\"x\"}"), "not an object": []byte(`[6]`),
		"no action": []byte(`{"seq":6,"ts":1}`)}
	for name, l := range bad {
		seq := int64(6)
		if name == "a gap in seq" {
			seq = 7
		}
		if err := tcp.AuditEnqueue(seq, l, false); !errors.Is(err, ErrAuditInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(u.all()) != 0 {
		t.Error("the UDP receiver got something of an audit record")
	}
}

// T-C03-64 (g), the interim order of B19 (c): 300 records queued, then the closing remote_lost,
// the target back: the 300 in seq order, the closing record last of that mode, before any record
// of the next mode.
func TestAuditClosingOrder(t *testing.T) {
	ctx := testCtx(t)
	r := newTCPReceiver(t, nil)
	down := &switchDialer{to: r.addr()}
	s := New(Options{Clock: newClock(), Target: Target{Kind: KindTCP, Host: "192.0.2.20", Port: 514, IP: true},
		Dialer: down, PlainConfirmed: confirmAll, writeTimeout: 1000 * time.Hour})
	defer s.Close()
	for seq := int64(1); seq <= 300; seq++ {
		if err := s.AuditEnqueue(seq, auditLine(seq, "command"), false); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AuditEnqueue(301, auditLine(301, "maintenance_off"), true); err != nil {
		t.Fatal(err)
	}
	down.up.Store(true)
	clk := s.o.Clock.(interface{ Advance(time.Duration) })
	waitFor(t, ctx, "the closing record", func() bool {
		clk.Advance(time.Second) // the reconnect backoff
		_, err := s.WaitDelivered(ctxDone(), 301)
		return err == nil
	})
	if err := s.AuditEnqueue(302, auditLine(302, "maintenance_on"), false); err != nil {
		t.Fatalf("the next mode's first record: %v", err)
	}
	if _, err := s.WaitDelivered(ctx, 302); err != nil {
		t.Fatal(err)
	}
	waitFor(t, ctx, "302 records received", func() bool { return len(r.all()) >= 302 })
	for i, m := range r.all() {
		if seqOf(t, m) != int64(i+1) {
			t.Fatalf("message %d has seq %d (%d connections)", i, seqOf(t, m), r.conns)
		}
	}
	if got := r.all()[300]; !bytes.Contains(got, []byte(" maintenance_off - ")) {
		t.Errorf("the closing record: %q", got)
	}
}

// cutDialer cuts its first connection after a number of frames: that write fails and the
// connection is closed (everything written before it reaches the receiver), as a network cut
// that the writer sees; later connections are whole.
type cutDialer struct {
	to    string
	after int
	used  atomic.Bool
	cut   atomic.Bool // the first connection was cut
}

func (d *cutDialer) DialContext(ctx context.Context, network, _ string) (net.Conn, error) {
	c, err := mapDialer{d.to}.DialContext(ctx, network, d.to)
	if err != nil || d.used.Swap(true) {
		return c, err
	}
	return &cutConn{TCPConn: c.(*net.TCPConn), left: d.after, cut: &d.cut}, nil
}

type cutConn struct {
	*net.TCPConn
	left int
	cut  *atomic.Bool
}

func (c *cutConn) Write(p []byte) (int, error) {
	if c.left == 0 {
		c.cut.Store(true)
		_ = c.TCPConn.Close()
		return 0, errors.New("the connection was cut")
	}
	c.left--
	return c.TCPConn.Write(p)
}

// switchDialer fails until up is set.
type switchDialer struct {
	to string
	up atomic.Bool
}

func (d *switchDialer) DialContext(ctx context.Context, network, _ string) (net.Conn, error) {
	if !d.up.Load() {
		return failDialer{}.DialContext(ctx, network, d.to)
	}
	return mapDialer{d.to}.DialContext(ctx, network, d.to)
}

func ctxDone() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}
