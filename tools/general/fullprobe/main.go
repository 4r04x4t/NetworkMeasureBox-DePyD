//go:build !router

// Command fullprobe is a test helper of package P-10a (brief docs/briefs/P-10a.md B1), never
// packaged: it runs the full profile's daemon, as internal/fulld wires it for nmbd, on folders
// below one root of the caller's, for a number of seconds.
//
//	fullprobe --root DIR --seconds N [--speedtest]
//	fullprobe --root DIR --web-password | --web-password-clear
//	fullprobe --status [--json] | --outages | --results | --speedtest | --speedtest-cancel
//	        | --speedtest-direct | --web-password | --web-password-clear     (system.go)
//
// It is the workload the seccomp allow lists of amd64, arm64 and arm are traced from (package
// P-10a-1, tools/general/seccomp.sh): it calls sandbox.Install as nmbd does, does NOT call
// sandbox.Require, and runs the daemon body without the proof (routerd.RunUnfiltered, which
// exists only in a build with the tag nmbprobe: body_probe.go; built without that tag this
// program has no body and says so). On a real kernel the filter is therefore ON while the
// daemon runs ("sandbox_state":"installed"), as in the shipped nmbd; under QEMU user mode,
// which has no seccomp, the same body runs with no filter ("sandbox_state":"unsupported") and
// its trace shows every call it makes. The shipped nmbd has no such way: without the filter it
// refuses to start.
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
//
// --web-password reads the web page's password from standard input and stores its hash in
// DIR/etc/web-login, and --web-password-clear removes that file: the clients of nmbd's options
// of the same names, on the root's places, behind the same filter (webpassword.go).
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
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
	// As in nmbd: the filter is asked for before anything else. Under QEMU user mode the
	// kernel call is answered ENOSYS, so this reports "unsupported" and installs nothing.
	outcome := sandbox.Install(sandbox.On)
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, outcome.State(), clk, began))
}

// options are the parsed arguments.
type options struct {
	root    string
	seconds int
	speed   bool
	// web and webClear: set or remove the web page's login file instead of running the daemon.
	web, webClear bool
}

// parse reads the arguments; ok false is a usage error.
func parse(args []string, stderr io.Writer) (options, bool) {
	fs := flag.NewFlagSet("fullprobe", flag.ContinueOnError)
	fs.SetOutput(stderr)
	root := fs.String("root", "", "the root (an absolute path) that holds run/nmbd, lib/nmbd and etc")
	seconds := fs.Int("seconds", 0, "how long the daemon runs before it is asked and stopped")
	speed := fs.Bool("speedtest", false, "ask the daemon for a person's iPerf3 speed test before the stop")
	web := fs.Bool("web-password", false, "store the web page's password, read from standard input, below the root")
	webClear := fs.Bool("web-password-clear", false, "remove the web page's login file below the root")
	bad := fs.Parse(args) != nil || fs.NArg() > 0 || !filepath.IsAbs(*root) || filepath.Clean(*root) != *root
	if *web || *webClear {
		// a login mode stands alone beside --root
		bad = bad || (*web && *webClear) || *seconds != 0 || *speed
	} else {
		bad = bad || *seconds < minSeconds || *seconds > maxSeconds
	}
	if bad {
		_, _ = io.WriteString(stderr, marker+"; usage: fullprobe --root DIR --seconds N [--speedtest] | --root DIR --web-password | --root DIR --web-password-clear\n")
		return options{}, false
	}
	return options{root: *root, seconds: *seconds, speed: *speed, web: *web, webClear: *webClear}, true
}

// places are the full profile's places below root, all the caller's own, with the link
// watcher on as in the product (the workload runs in its own network namespace).
func places(root string) fulld.Places {
	uid, gid := uint32(os.Getuid()), uint32(os.Getgid()) // #nosec G115 -- a uid and a gid are never negative on Linux
	return fulld.Places{RunRoot: filepath.Join(root, "run"), StateRoot: filepath.Join(root, "lib"),
		ConfFolder: filepath.Join(root, "etc"), WebLogin: filepath.Join(root, "etc", "web-login"),
		RootUID: uid, UID: uid, GID: gid, Known: true, Links: true}
}

func run(args []string, stdout, stderr io.Writer, state sandbox.State, clk clock.Clock, began clock.Mono) int {
	if !hasRoot(args) {
		mode, asJSON, ok := parseSystem(args)
		if !ok {
			_, _ = io.WriteString(stderr, marker+"; usage: fullprobe --root DIR ... | --status [--json] | --outages | --results | --speedtest | --speedtest-cancel | --speedtest-direct | --web-password | --web-password-clear\n")
			return exitUsage
		}
		if !hasBody {
			return noBody(stderr)
		}
		return runSystem(mode, asJSON, fulld.System(), os.Stdin, stdout, stderr)
	}
	o, ok := parse(args, stderr)
	if !ok {
		return exitUsage
	}
	if !hasBody {
		return noBody(stderr)
	}
	p := places(o.root)
	if o.web || o.webClear {
		return webPassword(p, o.webClear, os.Stdin, stdout, stderr)
	}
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

// noBody says that this build has no body and gives its code.
func noBody(stderr io.Writer) int {
	_, _ = io.WriteString(stderr, marker+"; built without the tag nmbprobe: it has no daemon body\n")
	return exitNoBody
}

// hasRoot tells the modes below a root (--root given, in any of the flag package's spellings)
// from the system modes.
func hasRoot(args []string) bool {
	for _, a := range args {
		if a == "--root" || a == "-root" || strings.HasPrefix(a, "--root=") || strings.HasPrefix(a, "-root=") {
			return true
		}
	}
	return false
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
