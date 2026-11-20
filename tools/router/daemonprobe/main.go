// Command daemonprobe is a test helper of package RT-1043b1 (brief RT-1043b 5.2, 6.2), never
// packaged: the workload of router:seccomp-trace for the router daemon.
//
//	daemonprobe --run-root DIR --uid N [--once]
//
// qemu-mips-static answers seccomp(2) with ENOSYS, so nmbd --daemon refuses to start there
// (sandbox.Require), and that refusal is the test of the shipped binary. To trace the system
// calls of the daemon body all the same, this program calls sandbox.Install exactly as nmbd
// does, does NOT call sandbox.Require, and runs routerd.Run on the run root DIR, whose folder
// "nmbd" (mode 0750) must belong to user N, as must DIR itself (the caller's own uid: it is given,
// not asked for with getuid, so that the trace holds no call the daemon does not make). With --once it sends
// itself SIGHUP, SIGPIPE and SIGTERM before the daemon starts, so the run goes through the start,
// one ignored signal and the clean stop and then ends.
//
// nmbd has no such path: cmd/nmbd reaches routerd.Run only behind sandbox.Require.
package main

import (
	"flag"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"nmb/internal/clock"
	"nmb/internal/routerd"
	"nmb/internal/sandbox"
	"nmb/internal/statefile"
)

const (
	exitUsage  = 2
	folderName = "nmbd"
	folderMode = 0o750
	// noUID is (uid_t)-1, which is no user; also the flag's "not given".
	noUID = 1<<32 - 1
)

func main() {
	// As in nmbd: the filter is asked for before anything else.
	state := sandbox.Install(sandbox.On)
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, state))
}

func run(args []string, stdout, stderr io.Writer, state sandbox.State) int {
	fs := flag.NewFlagSet("daemonprobe", flag.ContinueOnError)
	fs.SetOutput(stderr)
	root := fs.String("run-root", "", "the run root (an absolute path); its folder nmbd must exist")
	owner := fs.Uint("uid", noUID, "the uid that owns the run root and its folder nmbd")
	once := fs.Bool("once", false, "send itself SIGHUP, SIGPIPE and SIGTERM, so the daemon stops after its start")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 || !filepath.IsAbs(*root) || *owner >= noUID {
		return exitUsage
	}
	signals, stop := routerd.Signals()
	defer stop()
	if *once {
		for _, sig := range []syscall.Signal{syscall.SIGHUP, syscall.SIGPIPE, syscall.SIGTERM} {
			_ = syscall.Kill(syscall.Getpid(), sig)
		}
	}
	uid := uint32(*owner) // #nosec G115 -- below noUID, checked above
	return routerd.Run(routerd.Deps{
		Clock: clock.New(nil, nil),
		Folder: routerd.Folder{
			Root:     *root,
			RootRule: statefile.DirRule{UID: uid, GID: statefile.AnyGroup},
			Name:     folderName,
			Rule:     statefile.DirRule{UID: uid, GID: statefile.AnyGroup, Mode: folderMode},
		},
		Stdout:  stdout,
		Stderr:  stderr,
		Signals: signals,
		Pid:     os.Getpid(),
		Sandbox: state.String(),
	})
}
