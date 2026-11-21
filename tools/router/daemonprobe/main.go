// Command daemonprobe is a test helper of package RT-1043b1 (brief RT-1043b 5.2, 6.2), never
// packaged: the workload of router:seccomp-trace for the router daemon.
//
//	daemonprobe --run-root DIR --uid N [--once]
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
// one ignored signal and the clean stop and then ends.
//
// nmbd has no such path: routerd.Run takes the proof only sandbox.Require makes, and nmbd is
// never built with the tag nmbprobe (router:build checks the tags the binary records).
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
	exitUsage = 2
	// exitNoBody: built without the tag nmbprobe.
	exitNoBody = 3
	folderName = "nmbd"
	folderMode = 0o750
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

func run(args []string, stdout, stderr io.Writer, state sandbox.State) int {
	fs := flag.NewFlagSet("daemonprobe", flag.ContinueOnError)
	fs.SetOutput(stderr)
	root := fs.String("run-root", "", "the run root (an absolute path); its folder nmbd must exist")
	owner := fs.Uint("uid", noUID, "the uid that owns the run root and its folder nmbd")
	once := fs.Bool("once", false, "send itself SIGHUP, SIGPIPE and SIGTERM, so the daemon stops after its start")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 || !filepath.IsAbs(*root) || *owner >= noUID {
		_, _ = io.WriteString(stderr, marker+"; usage: daemonprobe --run-root DIR --uid N [--once]\n")
		return exitUsage
	}
	if !hasBody {
		_, _ = io.WriteString(stderr, marker+"; built without the tag nmbprobe: it has no daemon body\n")
		return exitNoBody
	}
	stop, other, release := routerd.Signals()
	defer release()
	if *once {
		for _, sig := range []syscall.Signal{syscall.SIGHUP, syscall.SIGPIPE, syscall.SIGTERM} {
			_ = syscall.Kill(syscall.Getpid(), sig)
		}
	}
	uid := uint32(*owner) // #nosec G115 -- below noUID, checked above
	return runBody(state, routerd.Deps{
		Clock: clock.New(nil, nil),
		Folder: routerd.Folder{
			Root:     *root,
			RootRule: statefile.DirRule{UID: uid, GID: statefile.AnyGroup},
			Name:     folderName,
			Rule:     statefile.DirRule{UID: uid, GID: statefile.AnyGroup, Mode: folderMode},
		},
		Stdout:  stdout,
		Stderr:  stderr,
		Stop:    stop,
		Signals: other,
		Pid:     os.Getpid(),
	})
}
