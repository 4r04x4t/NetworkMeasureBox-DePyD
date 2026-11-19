package clock_test

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/testbed/conformance"
)

// realUnit is the suite's unit on the real clock: long enough for the loaded shared PC (nice 10,
// GOMAXPROCS 2, load about 10 on 4 threads: 25 ms flaked on amd64, 100 ms under QEMU arm v7),
// so the suite takes about 6 s.
const realUnit = 200 * time.Millisecond

func realDriver() conformance.ClockDriver {
	return conformance.ClockDriver{
		Kind: conformance.Real,
		New: func(testing.TB) clock.Clock {
			return clock.New(clock.NewMonoBoot(time.Hour), nil)
		},
		Advance: func(t testing.TB, c clock.Clock, d time.Duration) {
			if err := c.Sleep(context.Background(), d); err != nil {
				t.Fatal(err)
			}
		},
		Settle: func(t testing.TB, c clock.Clock) {
			if err := c.Sleep(context.Background(), realUnit/5); err != nil {
				t.Fatal(err)
			}
		},
		Unit: realUnit,
		NewZoned: func(t testing.TB, zone string, db clock.ZoneDB) clock.Clock {
			if db.Present {
				db.Path = clock.ZoneTree(t) // never the host's zone database
			}
			return clock.New(nil, clock.NewZones(db, zone, true))
		},
	}
}

// T-C05-13: F-06a's clock suite on the real clock, every case but the fake-only one.
func TestClockSuiteOnRealClock(t *testing.T) {
	d := realDriver()
	ran := conformance.ClockSuite(t, d)
	if len(ran) != 12 {
		t.Fatalf("ran %d cases on the real clock, want 12: %v", len(ran), ran)
	}
}

// T-C05-13: ctx.Deadline() of WithTimeout is a real wall time carrying a monotonic reading.
func TestWithTimeoutDeadlineIsReal(t *testing.T) {
	const d = 200 * time.Millisecond
	c := clock.New(nil, nil)
	w0 := c.Wall()
	ctx, cancel := c.WithTimeout(context.Background(), d)
	defer cancel()
	w1 := c.Wall()
	dl, ok := ctx.Deadline()
	if !ok {
		t.Fatal("no deadline")
	}
	if dl.Before(w0.Add(d-20*time.Millisecond)) || dl.After(w1.Add(d+20*time.Millisecond)) {
		t.Fatalf("deadline %v not within 200 ms ± 20 ms of %v..%v", dl, w0, w1)
	}
	if !strings.Contains(dl.String(), "m=") {
		t.Fatalf("the deadline %q carries no monotonic reading", dl.String())
	}
}

// T-C05-13: a TLS handshake against a loopback listener that never answers ends at the clock's
// deadline, through the socket deadline the standard library takes from ctx.Deadline().
func TestHandshakeEndsAtClockDeadline(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	go func() {
		conn, aerr := ln.Accept()
		if aerr == nil {
			defer func() { _ = conn.Close() }()
			_, _ = io.Copy(io.Discard, conn) // reads the hello, never answers, until the client closes
		}
	}()
	c := clock.New(nil, nil)
	raw, err := (&net.Dialer{}).DialContext(context.Background(), "tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	ctx, cancel := c.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := c.Mono()
	tc := tls.Client(raw, &tls.Config{ServerName: "box.example", MinVersion: tls.VersionTLS12})
	err = tc.HandshakeContext(ctx)
	took := c.Mono().Sub(start)
	if err == nil || !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("handshake err %v, ctx %v", err, ctx.Err())
	}
	if took < 150*time.Millisecond || took > 2*time.Second {
		t.Fatalf("the handshake ended after %v, want about 200 ms", took)
	}
}

// T-C05-13 (O-F04-434): the cause of a zero or foreign Mono's deadline is the clock's own, and it
// wraps DeadlineExceeded; a reached Mono of the clock's own source gets a plain one.
func TestBadDeadlineCause(t *testing.T) {
	c := clock.New(nil, nil)
	for name, m := range map[string]clock.Mono{
		"zero": {}, "foreign": clock.NewManualSource().Mono(time.Second), "other real": clock.New(nil, nil).Mono(),
	} {
		ctx, cancel := c.WithDeadline(context.Background(), m)
		cause := context.Cause(ctx)
		cancel()
		if !clock.IsBadMonoCause(cause) || !errors.Is(cause, context.DeadlineExceeded) {
			t.Fatalf("%s: cause %v", name, cause)
		}
		if !strings.Contains(cause.Error(), "zero Mono or a Mono of another source") {
			t.Fatalf("%s: cause text %q", name, cause)
		}
	}
	past := c.Mono()
	ctx, cancel := c.WithDeadline(context.Background(), past)
	defer cancel()
	<-ctx.Done()
	if cause := context.Cause(ctx); cause != context.DeadlineExceeded {
		t.Fatalf("a reached own Mono: cause %v", cause)
	}
}
