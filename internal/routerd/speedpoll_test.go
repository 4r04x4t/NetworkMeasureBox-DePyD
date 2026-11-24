package routerd

import (
	"bytes"
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"nmb/internal/ipc"
	"nmb/internal/speed/runner"
	"nmb/internal/statefile"
)

// pollDaemon serves the runner's verbs on the bed's socket: speed.run answers job 7, speed.job
// gives no answer (unavailable) for its first silent questions, then the finished job.
func (b *bed) pollDaemon(silent int64) *atomic.Int64 {
	b.t.Helper()
	dir, err := b.folder().handles()
	if err != nil {
		b.t.Fatal(err)
	}
	var asked atomic.Int64
	specs := runner.Specs(ipc.Callers{Components: []string{RootComponent}})
	run := func(context.Context, *ipc.Request) (any, error) { return runner.RunAnswer{JobID: 7}, nil }
	job := func(context.Context, *ipc.Request) (any, error) {
		if asked.Add(1) <= silent {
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
	go func() { _ = srv.Serve(ln) }()
	b.t.Cleanup(func() { _ = srv.Close(); _ = dir.Close() })
	return &asked
}

// Round 2 M3: a job question without an answer is asked again on a new connection; the client
// prints the rows once the job is done. Past maxSilentPolls silent answers in a row it says which
// job did not end.
func TestSpeedTestAsksAgain(t *testing.T) {
	b := newBed(t)
	asked := b.pollDaemon(maxSilentPolls - 1)
	var o bytes.Buffer
	e := &syncBuf{}
	code := speedBody(SpeedDepsCLI{Clock: stepClock{b.clk}, Folder: b.folder(), Out: &o, Stderr: e})
	if code != ExitOK || !strings.Contains(o.String(), `"status":"ok"`) || asked.Load() != maxSilentPolls {
		t.Fatalf("exit %d out %q err %q asked %d", code, o.String(), e.String(), asked.Load())
	}
	c := newBed(t)
	c.pollDaemon(1 << 30)
	e = &syncBuf{}
	code = speedBody(SpeedDepsCLI{Clock: stepClock{c.clk}, Folder: c.folder(), Out: &o, Stderr: e})
	if code != ExitFailure || !strings.HasPrefix(e.String(), "nmbd: "+codeSpeedNoEnd+": job 7 not ended after") {
		t.Errorf("exit %d err %q", code, e.String())
	}
}
