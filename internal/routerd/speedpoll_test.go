package routerd

import (
	"bytes"
	"context"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"nmb/internal/ipc"
	"nmb/internal/speed/runner"
	"nmb/internal/statefile"
)

// connsAcceptor keeps the connections it accepted, so a test can end them from the server's side.
type connsAcceptor struct {
	ipc.Acceptor
	mu    sync.Mutex
	conns []*net.UnixConn
}

func (a *connsAcceptor) AcceptUnix() (*net.UnixConn, error) {
	c, err := a.Acceptor.AcceptUnix()
	if err == nil {
		a.mu.Lock()
		a.conns = append(a.conns, c)
		a.mu.Unlock()
	}
	return c, err
}

// dropAll ends every connection accepted so far.
func (a *connsAcceptor) dropAll() {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, c := range a.conns {
		_ = c.Close()
	}
	a.conns = nil
}

// pollDaemon serves the runner's verbs on the bed's socket: speed.run answers job 7, speed.job
// gives no answer (unavailable) for its first silent questions, then the finished job. With
// drop, each silent answer also ends every connection there is (a daemon restarted, a socket
// gone): only a client that dials again is answered afterwards.
func (b *bed) pollDaemon(silent int64, drop bool) *atomic.Int64 {
	b.t.Helper()
	dir, err := b.folder().handles()
	if err != nil {
		b.t.Fatal(err)
	}
	var asked atomic.Int64
	acc := &connsAcceptor{}
	specs := runner.Specs(ipc.Callers{Components: []string{RootComponent}})
	run := func(context.Context, *ipc.Request) (any, error) { return runner.RunAnswer{JobID: 7}, nil }
	job := func(context.Context, *ipc.Request) (any, error) {
		if asked.Add(1) <= silent {
			if drop {
				acc.dropAll()
			}
			return nil, ipc.NewError(ipc.CodeUnavailable, "busy router")
		}
		return runner.JobView{ID: 7, State: "done", Outcome: "ok", Rows: []runner.RowSummary{{ID: 1, Engine: "iperf3", Status: "ok", Stored: true}}}, nil
	}
	srv, err := ipc.NewServer(ipc.Config{Clock: b.clk, Self: []string{Component}, Peers: PeerTable{b.uid: RootComponent},
		Verbs: []ipc.Verb{{Spec: specs[0], Handle: run}, {Spec: specs[1], Handle: job}}})
	if err != nil {
		b.t.Fatal(err)
	}
	ln, err := ipc.Listen(dir, ipc.SocketName, statefile.AnyGroup)
	if err != nil {
		b.t.Fatal(err)
	}
	acc.Acceptor = ln
	go func() { _ = srv.Serve(acc) }()
	b.t.Cleanup(func() { _ = srv.Close(); _ = dir.Close() })
	return &asked
}

// Round 2 M3: a job question without an answer is asked again on a new connection; the client
// prints the rows once the job is done. Past maxSilentPolls silent answers in a row it says which
// job did not end.
func TestSpeedTestAsksAgain(t *testing.T) {
	b := newBed(t)
	asked := b.pollDaemon(maxSilentPolls-1, false)
	var o bytes.Buffer
	e := &syncBuf{}
	code := speedBody(SpeedDepsCLI{Clock: stepClock{b.clk}, Folder: b.folder(), Out: &o, Stderr: e})
	if code != ExitOK || !strings.Contains(o.String(), `"status":"ok"`) || asked.Load() != maxSilentPolls {
		t.Fatalf("exit %d out %q err %q asked %d", code, o.String(), e.String(), asked.Load())
	}
	c := newBed(t)
	c.pollDaemon(1<<30, false)
	e = &syncBuf{}
	code = speedBody(SpeedDepsCLI{Clock: stepClock{c.clk}, Folder: c.folder(), Out: &o, Stderr: e})
	if code != ExitFailure || !strings.HasPrefix(e.String(), "nmbd: "+codeSpeedNoEnd+": job 7 not ended after") {
		t.Errorf("exit %d err %q", code, e.String())
	}
}

// Round 3 minor: after a silent answer the client asks on a new connection; on the old one,
// which the daemon ended, it would never get the job's end.
func TestSpeedTestRedialsAfterSilence(t *testing.T) {
	b := newBed(t)
	b.pollDaemon(2, true)
	var o bytes.Buffer
	e := &syncBuf{}
	code := speedBody(SpeedDepsCLI{Clock: stepClock{b.clk}, Folder: b.folder(), Out: &o, Stderr: e})
	if code != ExitOK || !strings.Contains(o.String(), `"status":"ok"`) {
		t.Fatalf("exit %d out %q err %q", code, o.String(), e.String())
	}
}

// LOGFIX 7f: a job that did not end ok names each failed engine and its reason after how many
// were ok (before: only "speedtest_error: error").
func TestFailedEnginesNamed(t *testing.T) {
	rows := []runner.RowSummary{{Engine: "fastcom", Status: "ok"}, {Engine: "cloudflare", Status: "error", ReasonCode: "stream_loss"},
		{Engine: "rtr", Status: "not_run", ReasonCode: "rtr_terms_not_accepted"}, {Engine: "librespeed", Status: "ok"}}
	if got := failedEngines(rows); got != ": 2 of 4 ok cloudflare:stream_loss rtr:rtr_terms_not_accepted" {
		t.Fatalf("%q", got)
	}
	if got := cleanCode("error" + failedEngines(rows)); got != "error: 2 of 4 ok cloudflare:stream_loss rtr:rtr_terms_not_accepted" {
		t.Fatalf("cleaned %q", got)
	}
	if failedEngines(nil) != "" {
		t.Fatal("no rows")
	}
}
