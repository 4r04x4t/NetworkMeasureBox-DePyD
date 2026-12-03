//go:build !router

package librespeed

import (
	"bufio"
	"context"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"nmb/internal/speed"
)

// redirecting answers the ping URL with a redirect to location.
func redirecting(s *fakeSrv, location string) {
	s.handle = func(w *bufio.Writer, rq fakeReq) bool {
		_, _ = w.WriteString("HTTP/1.1 301 Moved\r\nLocation: " + location + "\r\nContent-Length: 0\r\n\r\n")
		return true
	}
}

// M17-R12: lowest connect time wins. Both probe connects of a take 50 ms, of b 10 ms; the
// driver steps to each of b's connects and waits until b's server saw it, then to a's.
func TestPickLowestConnect(t *testing.T) {
	b := newBed(t)
	b.cfg.Servers = []string{"https://a.example/", "https://b.example/"}
	b.serve("a.example:443", true)
	sb := b.serve("b.example:443", true)
	b.net.delay["a.example:443"] = 50 * time.Millisecond
	b.net.delay["b.example:443"] = 10 * time.Millisecond
	b.cfg.Server = ""
	b.pre = func() {
		for range 2 { // b's two connects, a's first one waiting throughout
			if b.clk.BlockUntilWaiters(2, 0) != nil {
				return
			}
			b.clk.Advance(10 * time.Millisecond)
			<-b.progress
		}
		b.clk.Advance(30 * time.Millisecond) // a's first connect ends at 50 ms
		if b.clk.BlockUntilWaiters(1, 0) == nil {
			b.clk.Advance(50 * time.Millisecond) // a's second
		}
	}
	req := b.request()
	req.Plan.Direction = speed.DirectionDown
	res := b.run(req, true)
	if rec(t, res)["server_host"] != "b.example" || len(paths(sb.requests(), "/garbage.php")) == 0 {
		t.Fatalf("chose %v %q", rec(t, res)["server_host"], res.Reason)
	}
}

func TestPickSkipsFailing(t *testing.T) {
	b := newBed(t)
	b.cfg.Servers = []string{"https://a.example/", "https://down.example/", "https://c.example/"}
	sa := b.serve("a.example:443", true)
	sa.handle = func(w *bufio.Writer, rq fakeReq) bool {
		_, _ = w.WriteString("HTTP/1.1 500 x\r\nContent-Length: 0\r\n\r\n")
		return true
	}
	b.serve("c.example:443", true)
	res := b.run(b.request(), true)
	m := rec(t, res)
	if m["server_host"] != "c.example" || res.Reason != "" {
		t.Fatalf("chose %v %q dropped %v", m["server_host"], res.Reason, m["dropped"])
	}
}

// M17-R12 (SPEED-TUNE bounds): of 40 list servers only the first 32 are probed, at most 16 at a time. Every probe
// waits 1 s of fake time to connect; the driver steps only once 4 of them wait.
func TestPickCandidateBounds(t *testing.T) {
	b := newBed(t)
	b.cfg.ListURL = "https://list.example/servers.php"
	var entries []string
	for i := range 40 {
		host := fmt.Sprintf("h%d.example", i)
		entries = append(entries, entryJSON(i+1, host, "https://"+host+"/"))
		b.net.delay[host+":443"] = time.Second
	}
	b.deps.Store = cacheOf(t, b.clk.Wall(), listJSON(entries...))
	b.pre = func() { _ = b.clk.BlockUntilWaiters(probeParallel, time.Second) }
	res := b.run(b.request(), true)
	addresses, most := b.net.dialed()
	if res.Reason != speed.ReasonServerUnreachable || addresses != maxCandidates || most != probeParallel {
		t.Fatalf("%q: %d addresses dialed (want %d), %d at once (want %d)", res.Reason, addresses, maxCandidates,
			most, probeParallel)
	}
	if addresses != 32 || probeParallel != 16 {
		t.Fatalf("bounds changed: %d candidates, %d at a time", addresses, probeParallel)
	}
}

// M17-R12: after 3 servers that connect but fail the check, no fourth is tried.
func TestPickThreeTries(t *testing.T) {
	b := newBed(t)
	var srvs []*fakeSrv
	for i := range 5 {
		host := fmt.Sprintf("t%d.example", i)
		b.cfg.Servers = append(b.cfg.Servers, "https://"+host+"/")
		s := b.serve(host+":443", true)
		s.handle = func(w *bufio.Writer, _ fakeReq) bool {
			_, _ = w.WriteString("HTTP/1.1 500 x\r\nContent-Length: 0\r\n\r\n")
			return true
		}
		srvs = append(srvs, s)
	}
	res := b.run(b.request(), true)
	checked := 0
	for _, s := range srvs {
		if len(s.requests()) > 0 {
			checked++
		}
	}
	if dropped, _ := rec(t, res)["dropped"].([]any); checked != 3 || len(dropped) != 3 || res.Reason != speed.ReasonServerError {
		t.Fatalf("%q: %d servers checked, dropped %v", res.Reason, checked, rec(t, res)["dropped"])
	}
}

// M17-R13: a bad certificate fails, and no plain connection is tried.
func TestBadCertNoDowngrade(t *testing.T) {
	b, _ := basic(t)
	b.deps.Roots = newCA(t).pool // another CA
	plain := b.serve("speed.example:80", false)
	res := b.run(b.request(), true)
	if res.Reason != ReasonTLSFailed || plain.connCount() != 0 || b.net.count("speed.example:80") != 0 {
		t.Fatalf("%q plain conns %d", res.Reason, plain.connCount())
	}
}

// M17-R14: plain HTTP only for declared servers and with allow_http.
func TestHTTPOnlyWhenDeclared(t *testing.T) {
	for _, allow := range []bool{false, true} {
		b := newBed(t)
		b.cfg.AllowHTTP = allow
		b.cfg.Servers = []string{"http://lan.example/"}
		b.cfg.Server = "lan.example"
		b.serve("lan.example:80", false)
		res := b.run(b.request(), true)
		if !allow && res.Reason != speed.ReasonNotConfigured {
			t.Fatalf("allow=false: %q", res.Reason)
		}
		if allow && (rec(t, res)["scheme"] != "http" || res.Reason != "") {
			t.Fatalf("allow=true: %v %q", rec(t, res)["scheme"], res.Reason)
		}
	}
	b := newBed(t)
	if _, ok := (&Engine{cfg: b.cfg}).scheme(Server{HTTPS: true, HTTPOK: true}); !ok {
		t.Fatal("https server not usable")
	}
	if https, _ := (&Engine{cfg: b.cfg}).scheme(Server{HTTPS: true, HTTPOK: true}); !https {
		t.Fatal("plain used where https is offered")
	}
}

// M17-R16: redirects.
func TestRedirectOtherHostRefused(t *testing.T) {
	b, s := basic(t)
	redirecting(s, "https://evil.example/backend/empty.php")
	other := b.serve("evil.example:443", true)
	res := b.run(b.request(), true)
	if res.Reason != ReasonRedirectRefused || other.connCount() != 0 {
		t.Fatalf("%q", res.Reason)
	}
}

func TestRedirectDowngradeRefused(t *testing.T) {
	b, s := basic(t)
	redirecting(s, "http://speed.example/backend/empty.php")
	b.serve("speed.example:80", false)
	res := b.run(b.request(), true)
	if res.Reason != ReasonRedirectRefused || b.net.count("speed.example:80") != 0 {
		t.Fatalf("%q", res.Reason)
	}
}

func TestRedirectUpgradeSameHost(t *testing.T) {
	b := newBed(t)
	b.cfg.Servers = []string{"http://up.example/"}
	redirecting(b.serve("up.example:80", false), "https://up.example/empty.php")
	tls := b.serve("up.example:443", true)
	res := b.run(b.request(), true)
	if rec(t, res)["scheme"] != "https" || res.Reason != "" || tls.connCount() == 0 {
		t.Fatalf("%v %q", rec(t, res)["scheme"], res.Reason)
	}
	if b.net.count("up.example:80") != 3 { // the two probe connects and the one check
		t.Fatalf("plain dials %d", b.net.count("up.example:80"))
	}
}

// A redirect during the transfer ends that direction.
func TestRedirectDuringTransfer(t *testing.T) {
	b, s := basic(t)
	s.handle = func(w *bufio.Writer, rq fakeReq) bool {
		if strings.Contains(rq.Target, "garbage.php") {
			_, _ = w.WriteString("HTTP/1.1 302 x\r\nLocation: https://speed.example/x\r\nContent-Length: 0\r\n\r\n")
			return true
		}
		return s.backend(w, rq)
	}
	req := b.request()
	req.Plan.Direction = speed.DirectionDown
	if res := b.run(req, true); res.Reason != ReasonRedirectRefused {
		t.Fatalf("%q", res.Reason)
	}
}

// M17-R17: an endless body ends with the window.
func TestEndlessBodyStops(t *testing.T) {
	b, s := basic(t)
	s.dlBytes = -1
	req := b.request()
	req.Plan.Direction = speed.DirectionDown
	res := b.run(req, true)
	if res.DownBps == nil || res.Reason != "" {
		t.Fatalf("%q", res.Reason)
	}
}

// M17-R18: a head that never comes times out on the fake clock.
func TestSlowHeadTimesOut(t *testing.T) {
	b, s := basic(t)
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold) })
	asked := make(chan struct{}, 1)
	s.handle = func(*bufio.Writer, fakeReq) bool { asked <- struct{}{}; <-hold; return false }
	e, _ := New(b.deps, b.cfg)
	b.startAll()
	got := make(chan speed.Result, 1)
	go func() { r, _ := e.Run(context.Background(), b.request()); got <- r }()
	<-asked // the check's ping request arrived; its two timers: ping timeout and head timeout
	if err := b.clk.BlockUntilPending(2, 0); err != nil {
		t.Fatal(err)
	}
	b.clk.Advance(pingTimeout)
	res := <-got
	if res.Reason != speed.ReasonTimeout {
		t.Fatalf("%q", res.Reason)
	}
}

// A body that stops sending: the bytes that came are counted, the window still ends.
func TestSlowBodyCountsArrived(t *testing.T) {
	b, s := basic(t)
	s.handle = func(w *bufio.Writer, rq fakeReq) bool {
		if !strings.Contains(rq.Target, "garbage.php") {
			return s.backend(w, rq)
		}
		_, _ = w.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 100000000\r\n\r\n")
		_, _ = w.Write(make([]byte, 1000))
		_ = w.Flush()
		s.tick()
		return false // the handler leaves; the connection closes after 1000 bytes
	}
	req := b.request()
	req.Plan.Direction = speed.DirectionDown
	res := b.run(req, true)
	if res.Usage.BytesDown < 1000 || res.DownBps != nil && *res.DownBps <= 0 {
		t.Fatalf("usage %d", res.Usage.BytesDown)
	}
}

// M17-R21: no body is held: allocations stay far below the bytes moved. Once the download has
// begun the fake clock does not step until want bytes arrived, so the bytes moved do not depend
// on the host's speed (a wall-paced window moved only ~8 MiB under qemu-arm-static).
func TestDownloadHeapBounded(t *testing.T) {
	const want = 16 << 20
	b, s := basic(t)
	s.dlBytes = 4 << 20 // several bodies per stream: each finished body must be let go
	req := b.request()
	req.Plan.Direction = speed.DirectionDown
	b.hold = func() {
		if n := req.Meter.Load().BytesDown; n == 0 || n >= want {
			return // stagger and connect (no transfer yet), or enough bytes already
		}
		stall := make(chan struct{})
		go func() {
			_ = b.clk.BlockUntilWaiters(1<<20, 60*time.Second) // real-time bound only
			close(stall)
		}()
		for req.Meter.Load().BytesDown < want {
			select {
			case <-b.progress:
			case <-stall:
				return // stuck for 60 s: let the window end; the byte check below fails
			}
		}
	}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	res := b.run(req, true)
	runtime.ReadMemStats(&after)
	if res.Usage.BytesDown < want {
		t.Fatalf("only %d bytes moved", res.Usage.BytesDown)
	}
	// the fake server's own buffers are in the same process: bound both at 1/2 of the bytes (holding the bodies would be 1/1 or more)
	if alloc := after.TotalAlloc - before.TotalAlloc; alloc > res.Usage.BytesDown/2 {
		t.Fatalf("allocated %d for %d bytes", alloc, res.Usage.BytesDown)
	}
}
