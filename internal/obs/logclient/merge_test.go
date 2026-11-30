package logclient

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"nmb/internal/ipc"
	obslog "nmb/internal/obs/log"
	"nmb/internal/status"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/tier"
)

func msgs(b Batch) []string {
	var out []string
	for _, r := range b.Records {
		var m struct {
			Msg string `json:"msg"`
		}
		_ = json.Unmarshal(r.Raw, &m)
		out = append(out, m.Msg)
	}
	return out
}

// T-C03-16 (REQ-RM-1205, REQ-RE-0331): two processes merged by time then seq, each record once
// across reads; lost after a ring overflow between two reads.
func TestMergeTwoProcesses(t *testing.T) {
	clk := fake.New(start(), nil)
	a := newProc(t, clk, obslog.CompNetd(), 11)
	b := newProc(t, clk, obslog.CompProbe(), 22)
	c := New(a, b)
	if _, err := c.Next(context.Background(), Args{}); err != nil { // the log_started lines
		t.Fatal(err)
	}
	for i := range 3 {
		a.log.Info("step", []string{"a1", "a2", "a3"}[i], obslog.Int("i", int64(i)))
		clk.Advance(100 * time.Millisecond)
		b.log.Info("step", []string{"b1", "b2", "b3"}[i], obslog.Int("i", int64(i)))
		clk.Advance(100 * time.Millisecond)
	}
	got, err := c.Next(context.Background(), Args{})
	if err != nil || len(got.Records) != 6 || msgs(got)[0] != "a1" || msgs(got)[1] != "b1" || msgs(got)[5] != "b3" || got.Lossy() {
		t.Fatalf("merged: %v %v lossy %v", msgs(got), err, got.Lossy())
	}
	if again, _ := c.Next(context.Background(), Args{}); len(again.Records) != 0 {
		t.Fatalf("records read twice: %v", msgs(again))
	}
	for i := range 6000 {
		a.log.Info("flood", "x", obslog.Int("i", int64(i)))
	}
	got, _ = c.Next(context.Background(), Args{})
	if got.Lost["netd"] != 1000 || len(got.Records) != obslog.RingLines {
		t.Fatalf("after an overflow: lost %v, %d records", got.Lost, len(got.Records))
	}
}

// T-C03-69 (O-F04-319): a restart of a source within the boot with the same pid and its seq past
// the old cursor: the client reads the new instance from its oldest record and marks the batch
// lost; a broken connection to the same instance continues from the cursor without a duplicate.
func TestCursorAcrossRestart(t *testing.T) {
	clk := fake.New(start(), nil)
	a := newProc(t, clk, obslog.CompNetd(), 11)
	c := New(a)
	for i := range 3 {
		a.log.Info("old", "old instance", obslog.Int("i", int64(i)))
	}
	if b, _ := c.Next(context.Background(), Args{}); len(b.Records) != 4 {
		t.Fatalf("first read: %v", msgs(b))
	}
	a.mu.Lock()
	a.fail = true // a broken connection
	a.mu.Unlock()
	if _, err := c.Next(context.Background(), Args{}); err == nil {
		t.Fatal("a failed source gave no error")
	}
	a.mu.Lock()
	a.fail = false
	a.mu.Unlock()
	a.log.Info("same", "same instance")
	if b, _ := c.Next(context.Background(), Args{}); len(b.Records) != 1 || b.Lossy() {
		t.Fatalf("after a broken connection: %v lossy %v", msgs(b), b.Lossy())
	}
	// A new process with the same pid (PrivatePIDs=, or a reused pid) writes past the old cursor.
	n := newProc(t, clk, obslog.CompNetd(), 11)
	for i := range 10 {
		n.log.Info("new", "new instance", obslog.Int("i", int64(i)))
	}
	n.inst = status.Instance{Boot: "00000001", RestartTS: 99}
	c.sources[0] = n
	b, _ := c.Next(context.Background(), Args{})
	if len(b.NewInstance) != 1 || len(b.Records) != 11 || msgs(b)[1] != "new instance" {
		t.Fatalf("a new instance: %v new %v", msgs(b), b.NewInstance)
	}
}

// T-C03-16 over the real socket: IPCSource reads log.tail and status.get of a component; log.follow
// streams the new lines. Follow reads the ring, which a rotation of the file never touches, so the
// stream goes on across a rotation by construction (the file's rotation is T-C03-10).
func TestIPCSourceAndFollow(t *testing.T) {
	clk := fake.New(start(), nil)
	p := newProc(t, clk, obslog.CompNetd(), 11)
	run, _ := host.Layout(t).Dir(host.RootRun)
	dir := serveProc(t, clk, p, run)
	ctx := tier.RealDeadline(t, 30*time.Second)
	src := &IPCSource{Comp: "netd", Clock: clk, Target: ipc.ComponentTarget(dir, me()),
		Specs: append(obslog.VerbSpecs(), ipc.Spec{Name: status.VerbGet, Callers: ipc.Callers{AnyComponent: true}})}
	defer func() { _ = src.Close() }()
	p.log.Info("over", "over the socket")
	b, err := New(src).Next(ctx, Args{})
	if err != nil || len(b.Records) != 2 {
		t.Fatalf("over IPC: %v %v", msgs(b), err)
	}
	cl, err := ipc.Dial(ctx, clk, src.Target, obslog.VerbSpecs())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cl.Close() }()
	var first obslog.Page
	last := b.Records[1]
	ev, err := cl.Stream(ctx, obslog.VerbFollow, Args{After: &obslog.Cursor{Boot: last.Boot, PID: last.PID, Seq: last.Seq}}, &first)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		p.log.Warn("followed", "a followed line", obslog.Int("i", int64(i)))
	}
	seen := 0
	for seen < 3 {
		var page obslog.Page
		if err := ev.Next(ctx, &page); err != nil {
			t.Fatal(err)
		}
		seen += len(page.Records)
	}
}
