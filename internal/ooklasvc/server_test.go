//go:build !router

package ooklasvc

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	nmbclock "nmb/internal/clock"
	"nmb/internal/speed/ookla"
)

type svcBed struct {
	path  string
	calls atomic.Int32
	last  atomic.Value
	s     *Server
}

func newSvc(t *testing.T, peer uint32, run Runner, setup ...func(*Server)) *svcBed {
	t.Helper()
	b := &svcBed{path: filepath.Join(t.TempDir(), "o.sock")}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: b.path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	if run == nil {
		run = func(_ context.Context, iface string, id uint32) ookla.Output {
			b.calls.Add(1)
			b.last.Store(Request{Op: opRun, Iface: iface, ServerID: id})
			return ookla.Output{Exit: 0, Stdout: []byte(`{"type":"result"}`)}
		}
	}
	b.s = &Server{Listener: ln, PeerUID: peer, Run: run, Clock: nmbclock.New(nil, nil)}
	for _, f := range setup {
		f(b.s)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = b.s.Serve(ctx) }()
	return b
}

func (b *svcBed) dial(ctx context.Context) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", b.path)
}

func self() uint32 { return uint32(os.Getuid()) } // #nosec G115 -- never negative on Linux

func TestServerRunsForPeer(t *testing.T) {
	b := newSvc(t, self(), nil)
	out := Client(b.dial)(context.Background(), "eth9", 7)
	if out.Exit != 0 || string(out.Stdout) != `{"type":"result"}` || b.calls.Load() != 1 {
		t.Fatalf("%+v calls %d", out, b.calls.Load())
	}
	if got := b.last.Load().(Request); got.Iface != "eth9" || got.ServerID != 7 {
		t.Fatalf("request %+v", got)
	}
}

func TestServerRefusesOtherUID(t *testing.T) {
	b := newSvc(t, self()+1, nil)
	out := Client(b.dial)(context.Background(), "eth9", 0)
	if !out.StartFailed || b.calls.Load() != 0 {
		t.Fatalf("stranger served: %+v", out)
	}
}

func rawAsk(t *testing.T, b *svcBed, line string) Response {
	t.Helper()
	c, err := b.dial(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	_, _ = c.Write([]byte(line + "\n"))
	ans, _ := bufio.NewReader(c).ReadBytes('\n')
	var r Response
	_ = json.Unmarshal(ans, &r)
	return r
}

func TestServerRefusesAnyOtherRequest(t *testing.T) {
	b := newSvc(t, self(), nil)
	for _, line := range []string{
		`{"op":"exec","iface":"eth0"}`, `{"op":"run","iface":"eth0","argv":["-v"]}`, `{"op":"run","iface":"../x"}`,
		`{"op":"run","iface":"a b"}`, `{"op":"run","server_id":2147483648}`, `{"op":"run"} {"op":"run"}`,
		`{"op":"run","iface":"` + strings.Repeat("e", 600) + `"}`, `not json`,
	} {
		if r := rawAsk(t, b, line); r.Refused != "bad_request" || r.Output != nil {
			t.Errorf("%q: %+v", line, r)
		}
	}
	if b.calls.Load() != 0 {
		t.Fatalf("%d runs", b.calls.Load())
	}
}

func TestServerOneRunAtATime(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	b := newSvc(t, self(), func(context.Context, string, uint32) ookla.Output {
		close(started)
		<-release
		return ookla.Output{}
	})
	done := make(chan ookla.Output)
	go func() { done <- Client(b.dial)(context.Background(), "", 0) }()
	<-started
	if r := rawAsk(t, b, `{"op":"run"}`); r.Refused != "busy" {
		t.Errorf("second run: %+v", r)
	}
	close(release)
	<-done
}

func TestClientCancelStopsRun(t *testing.T) {
	stopped, running := make(chan struct{}), make(chan struct{})
	b := newSvc(t, self(), func(ctx context.Context, _ string, _ uint32) ookla.Output {
		close(running)
		<-ctx.Done()
		close(stopped)
		return ookla.Output{Cancelled: true}
	})
	ctx, cancel := context.WithCancel(context.Background())
	res := make(chan ookla.Output)
	go func() { res <- Client(b.dial)(ctx, "", 0) }()
	<-running
	cancel()
	<-stopped
	if out := <-res; !out.Cancelled {
		t.Fatalf("%+v", out)
	}
}

func TestLoadInstallNeedsRootOwned(t *testing.T) {
	base := t.TempDir()
	if err := os.MkdirAll(ProgramDir(base), 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadInstall(base); err == nil {
		t.Fatal("a folder of the test user accepted")
	}
}

func TestLookupUID(t *testing.T) {
	pw := []byte("root:x:0:0::/root:/bin/sh\nnmbd:x:372:372::/:/usr/sbin/nologin\n")
	if u, ok := LookupUID(pw, "nmbd"); !ok || u != 372 {
		t.Fatal(u, ok)
	}
	if _, ok := LookupUID(pw, "root"); ok {
		t.Fatal("root accepted as the peer")
	}
}
