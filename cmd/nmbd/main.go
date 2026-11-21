// Command nmbd is the native NetworkMeasureBox program.
//
// --help and --version print the usage and the build information and do nothing else: they open
// no file or socket and change no setting (roadmap Phase 0, "--help"). --daemon is the router
// daemon of package RT-1043b1 (router build only; the full build refuses it).
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"runtime/debug"

	"nmb/internal/buildinfo"
	"nmb/internal/sandbox"
)

// Exit codes; docs/cli/nmbd.md lists the same.
const (
	exitOK      = 0
	exitFailure = 1
	exitUsage   = 2
)

// usage is the --help text. docs/cli/nmbd.md carries the same text; a test keeps them equal.
const usage = `Usage: nmbd --help | --version | --daemon

nmbd is the native NetworkMeasureBox program. This build has no measuring
yet. --help and --version change nothing and need no root.

Options:
  -h, --help   print this text and exit
  --version    print the build information and exit
  --daemon     router build only: run as the router daemon (started by the
               init script, not by hand). It writes log lines to standard
               output and its run markers below the run folder, and it
               refuses to start without its seccomp filter. It takes no
               other option.

Exit status: 0 for --help, --version and a daemon stopped by SIGTERM,
SIGINT or SIGQUIT; 2 for any other use; 1 when the output cannot be
written, the build information is missing, or the daemon cannot start (no
seccomp filter, run folder refused, another instance running); 70 after a
panic.
`

func main() {
	os.Exit(entry(machine(), os.Args[1:], os.Stdout, os.Stderr))
}

// system is everything entry takes from the process and the machine. main hands it the real
// ones (machine); the tests hand it recorders, so that what main does with the outcome of
// sandbox.Install is tested and not only read (verifier finding 2 of RT-1043b1).
type system struct {
	install  func(sandbox.Mode) sandbox.Outcome
	getenv   func(string) string
	setProcs func(int) int
	setLimit func(int64) int64
	setGC    func(int) int
	writeOOM func(string) error
	build    buildinfo.ReadFunc
	// daemon is --daemon of the build's profile; it gets what install returned.
	daemon func(state sandbox.Outcome, stdout, stderr io.Writer) int
}

// machine is the real system.
func machine() system {
	return system{
		install:  sandbox.Install,
		getenv:   os.Getenv,
		setProcs: runtime.GOMAXPROCS,
		setLimit: debug.SetMemoryLimit,
		setGC:    debug.SetGCPercent,
		writeOOM: writeOOM,
		build:    debug.ReadBuildInfo,
		daemon:   startDaemon,
	}
}

// entry is the whole program. Its first statement installs the filter (RT-1043a3 A3-R06: on
// before any flag or file is touched; the router profile asks for it with sandboxMode On, the
// full profile does not, A3-R11). --help and --version go on in every state; --daemon is handed
// what install returned and goes through sandbox.Require first (startDaemon of the profile,
// brief RT-1043b 3.1 point 2). Nothing here can make a state of its own: a sandbox.Outcome
// other than the refusing zero value comes from sandbox.Install only, and the daemon body
// takes only the proof sandbox.Require makes from it (second check of RT-1043b1, finding 1).
// The tests of entry_test.go hold the three statements all the same.
func entry(sys system, args []string, stdout, stderr io.Writer) int {
	state := sys.install(sandboxMode)
	applyProfile(sys.getenv, sys.setProcs, sys.setLimit, sys.setGC, sys.writeOOM, stderr)
	return run(args, stdout, stderr, sys.build, func(out, errOut io.Writer) int { return sys.daemon(state, out, errOut) })
}

// daemonFunc runs the daemon mode of the build's profile and returns the exit code.
type daemonFunc func(stdout, stderr io.Writer) int

// run handles one invocation and returns the exit code. It only writes to stdout and stderr.
func run(args []string, stdout, stderr io.Writer, read buildinfo.ReadFunc, daemon daemonFunc) int {
	fs := flag.NewFlagSet("nmbd", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	help := fs.Bool("help", false, "print the usage and exit")
	short := fs.Bool("h", false, "print the usage and exit")
	version := fs.Bool("version", false, "print the build information and exit")
	asDaemon := fs.Bool("daemon", false, "run as the router daemon")
	if err := fs.Parse(args); err != nil {
		return usageError(stderr, err)
	}
	switch {
	case fs.NArg() > 0:
		return usageError(stderr, fmt.Errorf("unexpected argument %q", fs.Arg(0)))
	case *asDaemon && (*help || *short || *version):
		return usageError(stderr, errors.New("--daemon takes no other option"))
	case *asDaemon:
		return daemon(stdout, stderr)
	case *help || *short:
		return write(stdout, stderr, usage)
	case *version:
		return printVersion(stdout, stderr, read)
	default:
		return usageError(stderr, errors.New("no option given"))
	}
}

func usageError(stderr io.Writer, err error) int {
	_, _ = fmt.Fprintf(stderr, "nmbd: %v\n\n%s", err, usage)
	return exitUsage
}

func printVersion(stdout, stderr io.Writer, read buildinfo.ReadFunc) int {
	fields, err := buildinfo.Read(read)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "nmbd: %v\n", err)
		return exitFailure
	}
	text := ""
	for _, f := range fields {
		text += f.Key + ": " + f.Value + "\n"
	}
	return write(stdout, stderr, text)
}

func write(stdout, stderr io.Writer, text string) int {
	if _, err := io.WriteString(stdout, text); err != nil {
		_, _ = fmt.Fprintf(stderr, "nmbd: writing output: %v\n", err)
		return exitFailure
	}
	return exitOK
}

// writeOOM writes the process's own oom_score_adj (used by the router profile only).
func writeOOM(value string) error {
	return os.WriteFile("/proc/self/oom_score_adj", []byte(value), 0)
}
