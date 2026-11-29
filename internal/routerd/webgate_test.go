package routerd

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/tier"
	"nmb/internal/web/lite"
)

// RTWEB-R13 (owner decision A): without [web] enabled = true the daemon makes no server and never
// calls Listen (no socket, no bind); the record says off. The speed bed's file has no [web].
func TestWebOffByDefault(t *testing.T) {
	for name, b := range map[string]*bed{"no settings read": newBed(t), "settings without [web]": speedBed(t, 0, false)} {
		var tries atomic.Int64
		d := b.deps()
		d.Web = webDeps(t, func() (lite.Listener, error) { tries.Add(1); return nil, errors.New("must not be called") })
		done := b.launch(d)
		b.waitCount(lastStartLine, 1)
		out := b.recordWith(`"web":"off"`)
		if !strings.Contains(out, `"web":"off"`) || strings.Contains(out, "web_conns") {
			t.Errorf("%s: record %s", name, out)
		}
		if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
			t.Fatalf("%s: exit %d", name, code)
		}
		if n, _ := b.out.count(`"event":"web_`); n != 0 || tries.Load() != 0 {
			t.Errorf("%s: %d web lines, Listen called %d times", name, n, tries.Load())
		}
	}
}

// notReady is a login that exists but is not set up (no password set yet).
type notReady struct{ readyLogin }

func (notReady) Ready() bool { return false }

// RTWEB-R13 (owner decision A, the hard rule): enabled = true without a login (this build) or with
// one that is not ready leaves the port closed: Listen is never called, one warning line, the
// record says no_login. The owner cannot open the page by mistake before the login lands.
func TestWebEnabledWithoutLoginStaysClosed(t *testing.T) {
	for name, login := range map[string]WebLogin{"no login": nil, "login not ready": notReady{}} {
		b := speedBed(t, 0, false)
		webOn(b)
		var tries atomic.Int64
		d := b.deps()
		d.Web = webDeps(t, func() (lite.Listener, error) { tries.Add(1); return nil, errors.New("must not be called") })
		d.Web.Login = login
		done := b.launch(d)
		b.waitCount(`"event":"web_refused_no_login"`, 1)
		b.waitCount(lastStartLine, 1)
		out := b.recordWith(`"web":"no_login"`)
		if !strings.Contains(out, `"web":"no_login"`) {
			t.Errorf("%s: record %s", name, out)
		}
		if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
			t.Fatalf("%s: exit %d", name, code)
		}
		if tries.Load() != 0 {
			t.Errorf("%s: Listen called %d times", name, tries.Load())
		}
		if n, _ := b.out.count(`"event":"web_listen`); n != 0 {
			t.Errorf("%s: %d listen lines", name, n)
		}
	}
}

// RTWEB-R7 (round 2, finding a): the gate lets one store read through at a time, and at most
// one per webResultsEvery for the newest page and one for older pages; a hammering client gets
// the newest page from its copy or 503 busy, and never waits for the store.
func TestResultsGateBoundsStoreReads(t *testing.T) {
	clk := fake.New(time.Date(2026, 11, 28, 14, 0, 0, 0, time.UTC), nil)
	var reads, most atomic.Int64
	release := make(chan struct{})
	g := &resultsGate{clk: clk, read: slowRead(&reads, &most, release)}
	first := make(chan error, 1)
	go func() { _, err := g.Page(0, 20); first <- err }()
	for reads.Load() == 0 {
		runtime.Gosched()
	}
	hammerDuringRead(t, g, &reads)
	close(release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	checkSameSecond(t, g, &reads, &most)
	clk.Advance(webResultsEvery)
	if p, err := g.Page(31, 20); err != nil || p.Rows[0].ID != 51 || reads.Load() != 3 {
		t.Fatalf("after the second: %+v %v, %d reads", p, err, reads.Load())
	}
	checkFailedReadKeepsCopy(t, g)
}

// hammerDuringRead: while the first read holds the store, 8 hammering clients: none waits,
// none reaches the store.
func hammerDuringRead(t *testing.T, g *resultsGate, reads *atomic.Int64) {
	t.Helper()
	var wg sync.WaitGroup
	var busy atomic.Int64
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			hammerGate(g, int64(i%2)*51, 500, &busy)
		}()
	}
	wg.Wait()
	if reads.Load() != 1 || busy.Load() != 8*500 {
		t.Fatalf("during a read: %d reads, %d busy answers", reads.Load(), busy.Load())
	}
}

// checkSameSecond: the same second, one older page is read (its own share); then the newest
// page comes from its copy, any older page is busy, and the store is not read again.
func checkSameSecond(t *testing.T, g *resultsGate, reads, most *atomic.Int64) {
	t.Helper()
	if p, err := g.Page(51, 50); err != nil || p.Rows[0].ID != 101 || reads.Load() != 2 {
		t.Fatalf("the first older page: %+v %v, %d reads", p, err, reads.Load())
	}
	for range 1000 {
		checkWithinSecond(t, g)
	}
	if reads.Load() != 2 || most.Load() != 1 {
		t.Fatalf("%d reads, at most %d at once", reads.Load(), most.Load())
	}
}

// checkFailedReadKeepsCopy: a failed read keeps the copy it had.
func checkFailedReadKeepsCopy(t *testing.T, g *resultsGate) {
	t.Helper()
	g.read = func(int64, int) (lite.ResultPage, error) { return lite.ResultPage{}, errors.New("stick") }
	if _, err := g.Page(0, 20); err == nil {
		t.Fatal("the failed read was not returned")
	}
	if p, err := g.Page(0, 20); err != nil || p.Rows[0].ID != 20 {
		t.Fatalf("the copy after a failed read: %+v %v", p, err)
	}
}

// slowRead is a store read that holds the store until release is closed, counting the reads and
// the most at once.
func slowRead(reads, most *atomic.Int64, release <-chan struct{}) func(int64, int) (lite.ResultPage, error) {
	var inFlight atomic.Int64
	return func(before int64, limit int) (lite.ResultPage, error) {
		reads.Add(1)
		n := inFlight.Add(1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		<-release // a slow stick: the read holds the store
		inFlight.Add(-1)
		return lite.ResultPage{Rows: []lite.ResultRow{{ID: before + int64(limit)}}}, nil
	}
}

// hammerGate asks the gate for the page before n times and counts the busy answers.
func hammerGate(g *resultsGate, before int64, n int, busy *atomic.Int64) {
	for range n {
		if _, err := g.Page(before, 20); errors.Is(err, lite.ErrBusy) {
			busy.Add(1)
		}
	}
}

// checkWithinSecond: within the second after the reads, the newest page comes from its copy and
// any other page is busy.
func checkWithinSecond(t *testing.T, g *resultsGate) {
	t.Helper()
	if p, err := g.Page(0, 20); err != nil || len(p.Rows) != 1 || p.Rows[0].ID != 20 {
		t.Fatalf("newest page from its copy: %+v %v", p, err)
	}
	if _, err := g.Page(51, 50); !errors.Is(err, lite.ErrBusy) {
		t.Fatalf("an older page within the second: %v", err)
	}
	if _, err := g.Page(0, 50); !errors.Is(err, lite.ErrBusy) {
		t.Fatalf("the newest page of another size within the second: %v", err)
	}
}

// RTWEB-R7 (round 2, finding a), on the daemon: bursts of 6 clients x 10 requests for
// /api/speed/results (the newest page and an older one) at one instant of the daemon's clock,
// then a tick: after each burst the loop is back at its timer within waitLimit; every request is
// answered (a read or the newest page's copy) or busy, and from the second burst on both pages
// are answered. TestResultsGateBoundsStoreReads holds
// the bound itself: one read at a time, at most one per webResultsEvery.
func TestHammeringResultsCannotHoldTheLoop(t *testing.T) {
	b := speedBed(t, 70, true)
	webOn(b)
	l := &webListener{ch: make(chan net.Conn), done: make(chan struct{})}
	d := b.deps()
	d.Web = webDeps(t, func() (lite.Listener, error) { return l, nil })
	done := b.launch(d)
	b.waitCount(`"event":"web_listen_ok"`, 1)
	const bursts, clients, each = 6, 6, 10
	var busyAll atomic.Int64
	for burst := range bursts {
		var wg sync.WaitGroup
		var olderOK, newestOK, busy atomic.Int64
		for i := range clients {
			wg.Add(1)
			go func() {
				defer wg.Done()
				resultsClient(t, l, i, each, &newestOK, &olderOK, &busy)
			}()
		}
		wg.Wait()
		busyAll.Add(busy.Load())
		if olderOK.Load()+newestOK.Load()+busy.Load() != clients*each || (burst > 0 && (olderOK.Load() == 0 || newestOK.Load() == 0)) {
			t.Errorf("burst %d: older page read %d times, newest answered %d, busy %d", burst, olderOK.Load(), newestOK.Load(), busy.Load())
		}
		if err := b.clk.BlockUntilPending(1, waitLimit); err != nil {
			t.Fatalf("burst %d: the loop did not come back to its timer: %v", burst, err)
		}
		b.clk.Advance(TickPeriod)
	}
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	if busyAll.Load() == 0 {
		t.Error("no request was turned away: the gate is not between the server and the store")
	}
}

// resultsClient is client i of a burst: each requests, the newest page and an older one in turn,
// counting the answers of each and the busy ones.
func resultsClient(t *testing.T, l *webListener, i, each int, newestOK, olderOK, busy *atomic.Int64) {
	for n := range each {
		target, ok := "/api/speed/results", newestOK
		if (n+i)%2 == 1 {
			target, ok = "/api/speed/results?before=40", olderOK
		}
		switch status, _ := webGetStatus(t, l, target); status {
		case 200:
			ok.Add(1)
		case 503:
			busy.Add(1)
		}
	}
}

// webGetStatus is webGet for a client goroutine: the status only, 0 when there was no answer.
func webGetStatus(t *testing.T, l *webListener, target string) (int, error) {
	client, server := net.Pipe()
	defer func() { _ = client.Close() }()
	stop := context.AfterFunc(tier.RealDeadline(t, webClientLimit), func() { _ = client.Close() })
	defer stop()
	select {
	case l.ch <- lanConn{server}:
	case <-l.done:
		return 0, errors.New("closed")
	}
	go func() {
		_, _ = io.WriteString(client, "GET "+target+" HTTP/1.1\r\nHost: 127.0.0.1\r\nAccept-Encoding: gzip\r\nConnection: close\r\n\r\n")
	}()
	line, err := bufio.NewReader(client).ReadString('\n')
	if f := strings.Fields(line); err != nil || len(f) < 2 {
		return 0, err
	}
	status, err := strconv.Atoi(strings.Fields(line)[1])
	_, _ = io.Copy(io.Discard, client)
	return status, err
}
