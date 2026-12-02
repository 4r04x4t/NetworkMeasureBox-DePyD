// Command fullprobe is a test helper of package P-10a (brief docs/briefs/P-10a.md B1), never
// packaged: it runs the full profile's daemon, as internal/fulld wires it for nmbd, on folders
// below one root of the caller's, for a number of seconds.
//
//	fullprobe --root DIR --seconds N [--speedtest]
//
// internal/sandbox has no seccomp allow list for amd64, arm64 or arm (package P-10a-1 is not
// written), so nmbd --daemon refuses to start in the full build (sandbox.Require), and that
// refusal is the behaviour of the shipped binary. To see the daemon measure on a PC, under QEMU
// user mode and on a real machine all the same, and to give P-10a-1 the workload its lists are
// traced from, this program calls sandbox.Install as the router's nmbd does, does NOT call
// sandbox.Require, and runs the daemon body without the proof (routerd.RunUnfiltered, which
// exists only in a build with the tag nmbprobe: body_probe.go; built without that tag this
// program has no body and says so). It runs with NO seccomp filter: its lines say
// "sandbox_state":"unsupported".
//
// DIR must be an absolute path owned by the caller and hold, made by the caller:
//
//	DIR/run/nmbd      mode 0750   the run folder (markers, probe.txt, the control socket)
//	DIR/lib/nmbd      mode 0700   the state folder (minute files, outages, speed test rows)
//	DIR/etc/nmb.conf  optional    settings, mode 0600 (made-up values only)
//
// The probe is the product's: the default targets, every 500 ms, over the real datagram ICMP
// socket. After N seconds (N from 5 to 3600) it asks the daemon for its status (JSON), its
// outages and, with --speedtest, a person's iPerf3 speed test against the server of
// DIR/etc/nmb.conf; then it stops the daemon with SIGTERM and returns its exit code. It prints
// how long the start took (from its own first statement until the run marker is written).
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"nmb/internal/clock"
	"nmb/internal/fulld"
	"nmb/internal/routerd"
	"nmb/internal/sandbox"
)

const (
	exitUsage = 2
	// exitNoBody: built without the tag nmbprobe.
	exitNoBody = 3
	// exitClient: the daemon stopped cleanly, but a client did not get its answer.
	exitClient = 4
	minSeconds = 5
	maxSeconds = 3600
	// startBound is how long the run marker is waited for, and startPoll how often it is looked for.
	startBound = 30 * time.Second
	startPoll  = 2 * time.Millisecond
	markerName = "run.json"
	// marker is in every build of this program (it is the usage line).
	marker = "fullprobe: test helper of P-10a, never packaged"
)

func main() {
	clk := clock.New(nil, nil)
	began := clk.Mono()
	// As in the router's nmbd: the filter is asked for before anything else. Off mips there is
	// no list, so this reports "unsupported" and installs nothing.
	outcome := sandbox.Install(sandbox.On)
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, outcome.State(), clk, began))
}

// options are the parsed arguments.
type options struct {
	root    string
	seconds int
	speed   bool
}

// parse reads the arguments; ok false is a usage error.
func parse(args []string, stderr io.Writer) (options, bool) {
	fs := flag.NewFlagSet("fullprobe", flag.ContinueOnError)
	fs.SetOutput(stderr)
	root := fs.String("root", "", "the root (an absolute path) that holds run/nmbd, lib/nmbd and etc")
	seconds := fs.Int("seconds", 0, "how long the daemon runs before it is asked and stopped")
	speed := fs.Bool("speedtest", false, "ask the daemon for a person's iPerf3 speed test before the stop")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 || !filepath.IsAbs(*root) || filepath.Clean(*root) != *root ||
		*seconds < minSeconds || *seconds > maxSeconds {
		_, _ = io.WriteString(stderr, marker+"; usage: fullprobe --root DIR --seconds N [--speedtest]\n")
		return options{}, false
	}
	return options{root: *root, seconds: *seconds, speed: *speed}, true
}

// places are the full profile's places below root, all the caller's own.
func places(root string) fulld.Places {
	uid, gid := uint32(os.Getuid()), uint32(os.Getgid()) // #nosec G115 -- a uid and a gid are never negative on Linux
	return fulld.Places{RunRoot: filepath.Join(root, "run"), StateRoot: filepath.Join(root, "lib"),
		ConfFolder: filepath.Join(root, "etc"), WebLogin: filepath.Join(root, "etc", "web-login"),
		RootUID: uid, UID: uid, GID: gid, Known: true}
}

func run(args []string, stdout, stderr io.Writer, state sandbox.State, clk clock.Clock, began clock.Mono) int {
	o, ok := parse(args, stderr)
	if !ok {
		return exitUsage
	}
	if !hasBody {
		_, _ = io.WriteString(stderr, marker+"; built without the tag nmbprobe: it has no daemon body\n")
		return exitNoBody
	}
	p := places(o.root)
	// The daemon's lines and the clients' answers go to one stdout from several goroutines.
	out := &lockedWriter{w: stdout}
	deps := fulld.WithSignals(fulld.Deps(p, out, stderr))
	// The caller's own uid stands for root here: the clients below run as the same user, and the
	// rows of --results and --outages are root's to ask for (routerd: speed.results).
	deps.Peers = routerd.PeerTable{p.UID: routerd.RootComponent}
	done := make(chan int, 1)
	go func() { done <- runBody(state, deps) }()
	reportStart(clk, began, filepath.Join(p.RunRoot, "nmbd", markerName), out, done)
	wait(clk, time.Duration(o.seconds)*time.Second, done)
	if len(done) > 0 {
		// the daemon ended by itself (a refused run folder, a second instance): its code, no client
		return <-done
	}
	clients := ask(p, o.speed, out, stderr)
	_ = syscall.Kill(syscall.Getpid(), syscall.SIGTERM)
	code := <-done
	if code == routerd.ExitOK && !clients {
		return exitClient
	}
	return code
}

// reportStart prints how long it took from the program's first statement until the daemon's
// run marker was there (REQ-RM-0004: under 1 s on a PC), or that it never came: the daemon
// ended first (done holds its code), or startBound passed.
func reportStart(clk clock.Clock, began clock.Mono, markerPath string, out io.Writer, done <-chan int) {
	ctx, cancel := clk.WithTimeout(context.Background(), startBound)
	defer cancel()
	for {
		if _, err := os.Lstat(markerPath); err == nil {
			_, _ = fmt.Fprintf(out, "fullprobe: start_ms %d\n", clk.Mono().Sub(began).Milliseconds())
			return
		}
		if len(done) > 0 || clk.Sleep(ctx, startPoll) != nil {
			_, _ = io.WriteString(out, "fullprobe: start_ms not reached\n")
			return
		}
	}
}

// wait lets the daemon run for d, or until it ended by itself.
func wait(clk clock.Clock, d time.Duration, done chan int) {
	ctx, cancel := clk.WithTimeout(context.Background(), d)
	defer cancel()
	select {
	case code := <-done:
		done <- code
	case <-ctx.Done():
	}
}

// ask runs the clients against the running daemon: the status as JSON, the outages, the speed
// test rows and, when asked for, a person's speed test. It reports whether each got its answer.
func ask(p fulld.Places, speed bool, out, stderr io.Writer) bool {
	ok := true
	note := func(what string, code int) {
		_, _ = fmt.Fprintf(out, "fullprobe: %s exit %d\n", what, code)
		ok = ok && code == routerd.ExitOK
	}
	note("status", runStatus(fulld.StatusDeps(p, true, out, stderr)))
	note("outages", runResults(fulld.ResultsDeps(p, true, out, stderr)))
	if speed {
		note("speedtest", runSpeedTest(routerd.SpeedDepsCLI{Folder: p.Folder(), Out: out, Stderr: stderr}))
	}
	note("results", runResults(fulld.ResultsDeps(p, false, out, stderr)))
	return ok
}

// lockedWriter serialises the writes of several goroutines.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}
