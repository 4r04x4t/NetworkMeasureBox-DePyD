package ipc

import (
	"context"
	"net"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"nmb/internal/statefile"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/tier"
)

// rootOwnedSocket is a kernel whose lstat shows the socket name owned by root, as the init
// system's RUN/db-bridge/ctl.sock is (F-04c 3.9.3, F-04d 4.9.2): on the PC every socket is the
// test user's.
type rootOwnedSocket struct {
	statefile.Ops
}

func (r rootOwnedSocket) Lstat(name string, st *syscall.Stat_t) error {
	if err := r.Ops.Lstat(name, st); err != nil {
		return err
	}
	if name == SocketName {
		st.Uid = 0
	}
	return nil
}

// T-C03-83, bridge form (review round 2, security 1; brief 3.11.3: for RUN/db-bridge/ctl.sock the
// server must be the bridge writer's user; F-04d 4.9.2: that socket is owned by root): a target
// whose socket owner (root, lstat through the handle) is not its server's user (SO_PEERCRED)
// connects; the socket owner and the server's user are each checked against their own field.
func TestBridgeSocketOwnedByTheInitSystem(t *testing.T) {
	b := newBed(t, []string{"db"}, echo("status.get", anyComponent()))
	root, err := statefile.OpenRootWith(rootOwnedSocket{statefile.SystemOps()}, "RUN", b.runPath,
		statefile.DirRule{UID: me(), GID: statefile.AnyGroup})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	d, err := root.Sub("netd", statefile.DirRule{UID: me(), GID: statefile.AnyGroup, Mode: 0o750})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	cl, err := Dial(b.ctx, b.clk, Target{Dir: d, Name: SocketName, Owner: 0, UID: me()}, nil)
	if err != nil {
		t.Fatalf("a root-owned socket served by the writer's user: %v", err)
	}
	if err := cl.Call(b.ctx, "status.get", nil, nil); err != nil {
		t.Fatalf("call: %v", err)
	}
	_ = cl.Close()
	for _, bad := range []Target{{Dir: d, Name: SocketName, Owner: me(), UID: me()},
		{Dir: d, Name: SocketName, Owner: 0, UID: me() + 1}} {
		_, err := Dial(b.ctx, b.clk, bad, nil)
		if e, ok := err.(*Error); !ok || e.Code != CodeRefused || e.Reason() != ReasonPeerMismatch {
			t.Fatalf("owner %d, server %d: %v, want refused peer_mismatch", bad.Owner, bad.UID, err)
		}
	}
}

// T-C03-83, socket activation (review round 2, security 1): the kernel records SO_PEERCRED at
// listen(2), so a socket the init system made shows the init system to every client, whoever
// accepts. The parent test is the init system: it makes the listening socket and lets the child,
// the server, inherit it as socket activation does (a descriptor without close-on-exec across
// exec). The child serves it after Activated. A first call tells the parent the child's pid and
// that Activated has run; a second connection must show that pid, not the parent's.
func TestActivatedListenerShowsItsServer(t *testing.T) {
	if host.InChild() {
		host.ReExec(t, "activated-server", activatedServer)
		return
	}
	p := host.Layout(t)
	run, err := p.Dir(host.RootRun)
	if err != nil {
		t.Fatal(err)
	}
	d := compDir(t, run, "db-bridge")
	ln, err := Listen(d, SocketName, statefile.AnyGroup)
	if err != nil {
		t.Fatal(err)
	}
	inherited := inheritable(t, ln)
	// The child's PDEATHSIG follows the OS thread that started it, and a goroutine that ends
	// locked to a thread ends the thread (the folder thread of every Dial does): this goroutine
	// keeps its thread until the child is done, so no folder thread can be that thread.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	child := host.Start(t, "activated-server", activatedServer)
	_ = syscall.Close(inherited)
	_ = ln.Close()
	ctx := tier.RealDeadline(t, 60*time.Second)
	clk := fake.New(time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC), nil)
	first := dialActivated(ctx, t, clk, d)
	var who struct {
		PID int `json:"pid"`
	}
	if err := first.Call(ctx, "status.get", nil, &who); err != nil || who.PID <= 0 {
		res := child.Wait()
		t.Fatalf("the child's server: %+v, %v; the child: %s %+v\n%s%s", who, err, res.ExitText(), res.Err, res.Stdout, res.Stderr)
	}
	second := dialActivated(ctx, t, clk, d)
	cred, err := Credentials(second.uc)
	if err != nil {
		t.Fatal(err)
	}
	_ = second.Call(ctx, "own_action.end", nil, nil) // lets the child end
	res := child.Wait()
	if cred.Pid != int32(who.PID) { // #nosec G115 -- a pid fits int32
		t.Fatalf("SO_PEERCRED shows pid %d (this process %d), want the serving child's %d", cred.Pid, os.Getpid(), who.PID)
	}
	if res.ExitCode != 0 {
		t.Fatalf("the child: %s\n%s", res.ExitText(), res.Stderr)
	}
}

func dialActivated(ctx context.Context, t *testing.T, clk *fake.FakeClock, d *statefile.Dir) *Client {
	t.Helper()
	cl, err := Dial(ctx, clk, ComponentTarget(d, me()), nil)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = cl.Close() })
	return cl
}

// inheritable is a duplicate of the listener's descriptor without close-on-exec (dup(2)), which a
// started child inherits, as a service inherits its socket from the init system.
func inheritable(t *testing.T, ln *Listener) int {
	t.Helper()
	rc, err := ln.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	fd := -1
	var derr error
	if err := rc.Control(func(s uintptr) { fd, derr = syscall.Dup(int(s)) }); err != nil || derr != nil {
		t.Fatalf("dup: %v %v", err, derr)
	}
	return fd
}

// activatedServer runs in the child: it finds the inherited socket (the parent's temporary
// socket name, which holds the parent's pid), serves it after Activated, answers status.get with
// its pid and ends after own_action.end.
func activatedServer(tb testing.TB) {
	ln := listenerOf(tb, inheritedSocket(tb))
	if err := Activated(ln); err != nil {
		tb.Fatalf("Activated: %v", err)
	}
	done := make(chan struct{})
	whoami := Verb{Spec: Spec{Name: "status.get", Callers: anyComponent()},
		Handle: func(context.Context, *Request) (any, error) { return map[string]int{"pid": os.Getpid()}, nil }}
	end := Verb{Spec: Spec{Name: "own_action.end", Callers: anyComponent()},
		Handle: func(context.Context, *Request) (any, error) { close(done); return nil, nil }}
	clk := fake.New(time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC), nil)
	srv, err := NewServer(Config{Clock: clk, Self: []string{"db"}, Verbs: []Verb{whoami, end},
		Peers: &peers{uid: me(), comps: []string{"web"}}})
	if err != nil {
		tb.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	select {
	case <-done:
	case <-tier.RealDeadline(tb, 60*time.Second).Done():
	}
	_ = srv.Close()
}

// inheritedSocket is the listening socket the parent let this process inherit: bound under the
// temporary name of the parent's Listen, which holds the parent's pid.
func inheritedSocket(tb testing.TB) int {
	prefix := "." + SocketName + "." + strconv.Itoa(os.Getppid()) + "."
	for fd := 3; fd < 1024; fd++ {
		sa, err := syscall.Getsockname(fd)
		if err != nil {
			continue
		}
		if u, ok := sa.(*syscall.SockaddrUnix); ok && strings.HasPrefix(u.Name, prefix) {
			return fd
		}
	}
	tb.Fatal("no inherited socket")
	return -1
}

// listenerOf is the inherited descriptor as a listener (what a service does with its fd 3).
func listenerOf(tb testing.TB, fd int) *net.UnixListener {
	f := os.NewFile(uintptr(fd), "activated") // #nosec G115 -- a descriptor number fits uintptr
	defer func() { _ = f.Close() }()
	l, err := net.FileListener(f)
	if err != nil {
		tb.Fatal(err)
	}
	ul, ok := l.(*net.UnixListener)
	if !ok {
		tb.Fatal("the inherited socket is not a Unix listener")
	}
	return ul
}
