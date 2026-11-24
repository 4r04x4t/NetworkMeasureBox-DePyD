// Command daemonprobe is a test helper of packages RT-1043b1 and RT-1043b2 (brief RT-1043b 5.2,
// 6.2), never packaged: the workload of router:seccomp-trace for the router daemon and its
// status client.
//
//	daemonprobe --run-root DIR --uid N [--once | --status [--speed DIR] | --probe]
//
// qemu-mips-static answers seccomp(2) with ENOSYS, so nmbd --daemon refuses to start there
// (sandbox.Require), and that refusal is the test of the shipped binary. To trace the system
// calls of the daemon body all the same, this program calls sandbox.Install exactly as nmbd
// does, does NOT call sandbox.Require, and runs the daemon body without the proof
// (routerd.RunUnfiltered, which exists only in a build with the tag nmbprobe: body_probe.go;
// built without that tag this program has no body and says so) on the run root DIR, whose folder
// "nmbd" (mode 0750) must belong to user N, as must DIR itself (the caller's own uid: it is given,
// not asked for with getuid, so that the trace holds no call the daemon does not make). With --once it sends
// itself SIGHUP, SIGPIPE and SIGTERM before the daemon starts, so the run goes through the start,
// one ignored signal and the clean stop and then ends. With --status it runs the daemon body
// and, against it, the status client (routerd.StatusUnfiltered: plain, then JSON) until the
// daemon answers ok, then stops the daemon with SIGTERM: the trace then holds the socket's
// calls of both ends. The machine's own boot source, clock-sync reader and memory reader are
// used, as nmbd uses them. With --status --speed DIR (SPD-1 round 2, F8) the daemon also has
// the speed foundation on DIR, and the results client asks it after the status client (speed.go);
// when DIR's settings name an iPerf3 server (package M-04a), the speed test client then asks the
// daemon for a person's run against it and waits for its one row.
// With --probe (package M-01) it runs the daemon body with its ICMP probe for probeRun, pinging
// the loopback address (AllowLoopback: the one user of that switch) every probeInterval over the
// real datagram ICMP socket, then stops it with SIGTERM: the trace then holds the echo socket's
// calls (socket, setsockopt, sendto, recvmsg).
//
// nmbd has no such path: routerd.Run takes the proof only sandbox.Require makes, and nmbd is
// never built with the tag nmbprobe (router:build checks the tags the binary records).
package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"
	"syscall"
	"time"

	"nmb/internal/clock"
	"nmb/internal/probe/echo"
	"nmb/internal/probe/engine"
	"nmb/internal/probe/sock"
	"nmb/internal/routerd"
	"nmb/internal/sandbox"
	"nmb/internal/statefile"
	"nmb/internal/statefile/kernrand"
)

const (
	exitUsage = 2
	// exitNoBody: built without the tag nmbprobe.
	exitNoBody = 3
	// exitNoAnswer: --status, and the daemon never answered ok.
	exitNoAnswer = 4
	// How often and how far apart the status client asks before it gives up.
	statusTries = 100
	statusPause = 100 * time.Millisecond
	folderName  = "nmbd"
	folderMode  = 0o750
	// noUID is (uid_t)-1, which is no user; also the flag's "not given".
	noUID = 1<<32 - 1
	// marker is in every build of this program (it is the usage line): router:probes
	// (tools/router/probes.sh) looks for it inside every file of the package, so that this
	// helper is found there whatever its file is called.
	marker = "daemonprobe: test helper of RT-1043b1, never packaged"
)

func main() {
	// As in nmbd: the filter is asked for before anything else.
	outcome := sandbox.Install(sandbox.On)
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, outcome.State()))
}

// options are the parsed arguments.
type options struct {
	root         string
	uid          uint32
	once, status bool
	probe        bool
	speedDir     string
}

// parse reads the arguments; ok false is a usage error.
func parse(args []string, stderr io.Writer) (options, bool) {
	fs := flag.NewFlagSet("daemonprobe", flag.ContinueOnError)
	fs.SetOutput(stderr)
	root := fs.String("run-root", "", "the run root (an absolute path); its folder nmbd must exist")
	owner := fs.Uint("uid", noUID, "the uid that owns the run root and its folder nmbd")
	once := fs.Bool("once", false, "send itself SIGHUP, SIGPIPE and SIGTERM, so the daemon stops after its start")
	status := fs.Bool("status", false, "run the status client against the daemon, then stop the daemon")
	probe := fs.Bool("probe", false, "run the daemon with its ICMP probe on the loopback address, then stop it")
	speedDir := fs.String("speed", "", "with --status: the speed foundation on this folder (conf/, mnt/nmb-data/nmb), and the results client")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 || !filepath.IsAbs(*root) || *owner >= noUID || modes(*once, *status, *probe) > 1 ||
		*speedDir != "" && (!*status || !filepath.IsAbs(*speedDir)) {
		_, _ = io.WriteString(stderr, marker+"; usage: daemonprobe --run-root DIR --uid N [--once | --status [--speed DIR] | --probe]\n")
		return options{}, false
	}
	return options{root: *root, uid: uint32(*owner), once: *once, status: *status, probe: *probe, speedDir: *speedDir}, true // #nosec G115 -- below noUID, checked above
}

func run(args []string, stdout, stderr io.Writer, state sandbox.State) int {
	o, ok := parse(args, stderr)
	if !ok {
		return exitUsage
	}
	if !hasBody {
		_, _ = io.WriteString(stderr, marker+"; built without the tag nmbprobe: it has no daemon body\n")
		return exitNoBody
	}
	stop, other, release := routerd.Signals()
	defer release()
	if o.once {
		for _, sig := range []syscall.Signal{syscall.SIGHUP, syscall.SIGPIPE, syscall.SIGTERM} {
			_ = syscall.Kill(syscall.Getpid(), sig)
		}
	}
	deps := daemonDeps(o.root, o.uid, stdout, stderr, stop, other)
	if o.probe {
		deps.Probe = probeConfig()
		return withProbe(state, deps)
	}
	if !o.status {
		return runBody(state, deps)
	}
	if o.speedDir != "" {
		deps.Speed = speedFor(o.speedDir, o.uid)
		if err := seed(deps.Speed); err != nil {
			_, _ = io.WriteString(stderr, "daemonprobe: speed seed: "+err.Error()+"\n")
			return exitNoAnswer
		}
	}
	return withStatus(state, deps, stdout, stderr)
}

// daemonDeps are the daemon's dependencies on the run root, as nmbd wires them.
func daemonDeps(root string, uid uint32, stdout, stderr io.Writer, stop, other <-chan os.Signal) routerd.Deps {
	folder := routerd.Folder{
		Root:     root,
		RootRule: statefile.DirRule{UID: uid, GID: statefile.AnyGroup},
		Name:     folderName,
		Rule:     statefile.DirRule{UID: uid, GID: statefile.AnyGroup, Mode: folderMode},
	}
	return routerd.Deps{
		Boot:        routerd.NewBootSource(),
		Folder:      folder,
		Stdout:      stdout,
		Stderr:      stderr,
		Stop:        stop,
		Signals:     other,
		Pid:         os.Getpid(),
		ClockSynced: routerd.ClockSynced,
		Profile:     "router",
		// The caller's own uid stands for root here: the client below runs as the same user.
		Peers:  routerd.PeerTable{uid: routerd.RootComponent},
		Build:  debug.ReadBuildInfo,
		Memory: routerd.ReadMemory,
		// descriptor 2 moved onto the crash file, as nmbd does: its dup3 belongs in the trace
		Redirect: routerd.RedirectStderr,
	}
}

// modes counts the run modes given.
func modes(m ...bool) int {
	n := 0
	for _, on := range m {
		if on {
			n++
		}
	}
	return n
}

// The --probe run: until the daemon's probe_socket_open line (written at its first tick after
// the socket opened, about 5 s after the start; its requests go out every 200 ms meanwhile) or
// its probe_unavailable line (no socket: the trace step then fails on the missing open line),
// probeBound at most.
const (
	probeBound    = 60 * time.Second
	probeInterval = 200 * time.Millisecond
	probeRcvBuf   = 16 << 10
	probeQueue    = 16
	probeOpenLine = `"event":"probe_socket_open"`
	probeNoneLine = `"event":"probe_unavailable"`
)

// probeConfig pings the loopback address: the trace needs replies and has no network.
func probeConfig() *routerd.ProbeConfig {
	return &routerd.ProbeConfig{
		Targets:       []netip.Addr{netip.AddrFrom4([4]byte{127, 0, 0, 1})},
		Interval:      probeInterval,
		AllowLoopback: true,
		Open: func(f echo.Family, c clock.Clock) (engine.Conn, error) {
			return sock.Open(f, probeRcvBuf, probeQueue, c)
		},
		Random: kernrand.Read,
	}
}

// withProbe runs the daemon body until its probe_socket_open line, or probeBound, and stops it.
func withProbe(state sandbox.State, deps routerd.Deps) int {
	w := &watchWriter{w: deps.Stdout, want: [][]byte{[]byte(probeOpenLine), []byte(probeNoneLine)}, seen: make(chan struct{})}
	deps.Stdout = w
	done := make(chan int, 1)
	go func() { done <- runBody(state, deps) }()
	ctx, cancel := clock.New(nil, nil).WithTimeout(context.Background(), probeBound)
	defer cancel()
	select {
	case <-w.seen:
	case <-ctx.Done():
	}
	_ = syscall.Kill(syscall.Getpid(), syscall.SIGTERM)
	return <-done
}

// watchWriter passes every write on and closes seen once a write holds one of want (the daemon
// writes one whole line per write).
type watchWriter struct {
	w    io.Writer
	want [][]byte
	seen chan struct{}
	once sync.Once
}

func (w *watchWriter) Write(p []byte) (int, error) {
	for _, want := range w.want {
		if bytes.Contains(p, want) {
			w.once.Do(func() { close(w.seen) })
		}
	}
	return w.w.Write(p)
}

// withStatus runs the daemon body on a goroutine, asks it for its status until it answers ok
// (first plain, then once more as JSON), stops it with SIGTERM and returns its exit code, or
// exitNoAnswer when it never answered ok.
func withStatus(state sandbox.State, deps routerd.Deps, stdout, stderr io.Writer) int {
	// The daemon's lines and the client's answer go to one stdout from two goroutines.
	stdout = &lockedWriter{w: stdout}
	deps.Stdout = stdout
	done := make(chan int, 1)
	go func() { done <- runBody(state, deps) }()
	client := routerd.StatusDeps{Boot: routerd.NewBootSource(), Folder: deps.Folder, Out: io.Discard, Stderr: io.Discard}
	clk := clock.New(nil, nil)
	answered := false
	for try := 0; try < statusTries && !answered; try++ {
		if answered = runStatus(client) == routerd.ExitOK; !answered {
			_ = clk.Sleep(context.Background(), statusPause)
		}
	}
	if answered {
		client.Out, client.Stderr = stdout, stderr
		answered = runStatus(client) == routerd.ExitOK
		client.JSON = true
		answered = runStatus(client) == routerd.ExitOK && answered
	}
	if answered && deps.Speed.Enabled {
		code, rows := askResults(deps.Folder, stdout)
		_, _ = fmt.Fprintf(stdout, "daemonprobe: results exit %d rows %d\n", code, rows)
		answered = code == routerd.ExitOK && rows == seedRows
		if answered && deps.Speed.Config().Iperf.TargetHost != "" {
			code, rows = askSpeedTest(deps.Folder, stdout)
			_, _ = fmt.Fprintf(stdout, "daemonprobe: speedtest exit %d rows %d\n", code, rows)
			answered = code == routerd.ExitOK && rows == 1
		}
	}
	_ = syscall.Kill(syscall.Getpid(), syscall.SIGTERM)
	code := <-done
	if !answered {
		return exitNoAnswer
	}
	return code
}

// lockedWriter lets one write through at a time.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}
