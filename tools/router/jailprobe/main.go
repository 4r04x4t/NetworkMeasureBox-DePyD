// Command jailprobe is a test helper of package RT-1043a3-2 (brief RT-1043a3 4.4), never
// packaged: a static linux/mips program that stays alive under the same procd parameters as nmbd,
// so that the guest step system:jail has a living process to read /proc from.
//
//	jailprobe [--no-sandbox] [--once] [--net]
//
// Without --no-sandbox it first calls sandbox.Install(sandbox.On), exactly as nmbd's router
// build does. It then runs a small workload (a sleep, a timer, a goroutine on a second locked
// thread, a write to stdout) and waits for SIGTERM. With --once it sends itself SIGTERM after the
// workload, so router:seccomp-trace can trace the same path to its end. With --net (package
// SPD-1, brief SPD-1 R4, D3) the workload also makes the outbound sockets of the speed engines
// through internal/netx on loopback, with the link pinned to lo (netprobe.go).
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"sync"
	"syscall"
	"time"

	"nmb/internal/clock"
	"nmb/internal/sandbox"
)

const (
	exitOK      = 0
	exitFailure = 1
	exitUsage   = 2
	napTime     = 10 * time.Millisecond
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, installState, clock.New(nil, nil)))
}

// installState is sandbox.Install; the probe only prints the state.
func installState(mode sandbox.Mode) sandbox.State { return sandbox.Install(mode).State() }

func run(args []string, stdout, stderr io.Writer, install func(sandbox.Mode) sandbox.State, clk clock.Clock) int {
	fs := flag.NewFlagSet("jailprobe", flag.ContinueOnError)
	fs.SetOutput(stderr)
	noSandbox := fs.Bool("no-sandbox", false, "do not install the seccomp filter")
	once := fs.Bool("once", false, "send itself SIGTERM after the workload")
	withNet := fs.Bool("net", false, "also dial TCP and UDP on loopback through internal/netx")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		return exitUsage
	}
	mode := sandbox.On
	if *noSandbox {
		mode = sandbox.Off
	}
	state := install(mode)
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM)
	workload(clk)
	_, _ = fmt.Fprintf(stdout, "jailprobe: sandbox %s\n", state)
	if *withNet {
		if err := netWorkload(context.Background(), clk); err != nil {
			_, _ = fmt.Fprintf(stdout, "jailprobe: net failed: %v\n", err)
			return exitFailure
		}
		_, _ = fmt.Fprintln(stdout, "jailprobe: net ok")
	}
	if *once {
		_ = syscall.Kill(syscall.Getpid(), syscall.SIGTERM)
	}
	<-stop
	return exitOK
}

// workload: what the runtime does in a quiet daemon (sleep, timer, a second thread).
func workload(clk clock.Clock) {
	ctx := context.Background()
	_ = clk.Sleep(ctx, napTime)
	t := clk.NewTimer(napTime)
	<-t.C()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		runtime.LockOSThread()
		_ = clk.Sleep(ctx, napTime)
	}()
	wg.Wait()
}
