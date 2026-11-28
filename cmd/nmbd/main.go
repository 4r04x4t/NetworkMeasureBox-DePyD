// Command nmbd is the native NetworkMeasureBox program.
//
// --help and --version print the usage and the build information and do nothing else: they open
// no file or socket and change no setting (roadmap Phase 0, "--help"). --daemon is the router
// daemon of package RT-1043b1 and --status [--json] asks it for its status record (package
// RT-1043b2); --results prints the daemon's speed test rows (package SPD-1) and --outages its
// outage rows (package M-02a); --speedtest asks it
// for a speed test and --speedtest-cancel stops one (package M-04a); --web-password sets the
// password of the read-only web page from standard input and --web-password-clear removes it
// (package S-01r); all of them are of the router build only, the full build refuses them.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"runtime/debug"
	"strings"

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
const usage = `Usage: nmbd --help | --version | --daemon | --status [--json] | --results
            | --outages | --speedtest | --speedtest-cancel | --web-password
            | --web-password-clear

nmbd is the native NetworkMeasureBox program. --help and --version change
nothing and need no root.

Options:
  -h, --help   print this text and exit
  --version    print the build information and exit
  --daemon     router build only: run as the router daemon (started by the
               init script, not by hand). It pings its targets every 500 ms
               and writes minute summaries. It writes log lines to standard
               output, its run markers, minute file and control socket below
               the run folder, and minute files on the USB data stick when
               it is mounted; it refuses to start without its seccomp
               filter. It records an outage when every target is lost for
               15 seconds. Its read-only web page (TCP port 8080) is off
               until a password is set with --web-password and [web]
               enabled = true is in nmb.conf. It takes no other option.
  --status     router build only, as root: ask the running daemon for its
               status record and print it, one "key: value" line each. It
               writes nothing else and refuses to run without the seccomp
               filter. It takes no other option but --json.
  --json       with --status: print the answer as one JSON object
  --results    router build only, as root: ask the running daemon for its
               speed test rows and print each as one JSON line, oldest
               first. It writes nothing else, refuses to run without the
               seccomp filter and takes no other option.
  --outages    router build only, as root: ask the running daemon for the
               outages of the line it recorded and print each as one JSON
               line, oldest first, the open one last. It writes nothing
               else, refuses to run without the seccomp filter and takes
               no other option.
  --speedtest  router build only, as root: ask the running daemon for a
               speed test against the iPerf3 servers of its settings, wait
               for its end and print each of its rows as one JSON line. It
               refuses to run without the seccomp filter and takes no
               other option.
  --speedtest-cancel
               router build only, as root: ask the running daemon to stop
               its running and waiting speed tests and print its answer as
               one JSON line. It takes no other option.
  --web-password
               router build only, as root: read the password of the web
               page from standard input (one line, 10 to 128 bytes; never
               an argument, never a terminal: pipe it, for example
               read -rs P && printf '%s\n' "$P" | nmbd --web-password),
               store it as a slow hash in /etc/nmb/web-login (root:nmb,
               0640) and print "web-login: set". Every open session of
               the page ends. It takes no other option.
  --web-password-clear
               router build only, as root: remove /etc/nmb/web-login; the
               page's sessions end and its port stays closed from the next
               start. It takes no other option.

Exit status: 0 for --help, --version, a daemon stopped by SIGTERM,
SIGINT or SIGQUIT, --status when the daemon answered with a fresh record
in the state ok, --results and --outages when every row was printed
(also none), --speedtest when every row of the test is ok,
--speedtest-cancel when the daemon answered, and --web-password and
--web-password-clear when the file was written or removed; 2 for any
other use; 1 when the output cannot be written, the build information is
missing, the daemon cannot start (no seccomp filter, run folder refused,
another instance running), --status found no daemon, a record that is
not fresh, or a state other than ok, --results or --outages could not
ask the daemon or got a bad answer, or --speedtest was refused, could
not ask the daemon or had a row that is not ok, or --web-password was
refused (its reason code on stderr); 70 after a panic.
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
	// status is --status of the build's profile; it gets what install returned, too.
	status func(state sandbox.Outcome, asJSON bool, stdout, stderr io.Writer) int
	// results is --results (outages false; package SPD-1) and --outages (package M-02a) of the
	// build's profile; the same.
	results func(state sandbox.Outcome, outages bool, stdout, stderr io.Writer) int
	// speed is --speedtest (cancel false) and --speedtest-cancel of the build's profile
	// (package M-04a); the same.
	speed func(state sandbox.Outcome, cancel bool, stdout, stderr io.Writer) int
	// webPassword is --web-password (clear false) and --web-password-clear of the build's
	// profile (package S-01r); the same.
	webPassword func(state sandbox.Outcome, clear bool, stdout, stderr io.Writer) int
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
		status:   startStatus,
		results:  startResults,
		speed:    startSpeedTest,
		// the web page's password (package S-01r)
		webPassword: startWebPassword,
	}
}

// entry is the whole program. Its first statement installs the filter (RT-1043a3 A3-R06: on
// before any flag or file is touched; the router profile asks for it with sandboxMode On, the
// full profile does not, A3-R11). --help and --version go on in every state; --daemon and
// --status are handed what install returned and go through sandbox.Require first (startDaemon
// and startStatus of the profile, brief RT-1043b 3.1 point 2, 3.5). Nothing here can make a state of its own: a sandbox.Outcome
// other than the refusing zero value comes from sandbox.Install only, and the daemon body
// takes only the proof sandbox.Require makes from it (second check of RT-1043b1, finding 1).
// The tests of entry_test.go hold the three statements all the same.
func entry(sys system, args []string, stdout, stderr io.Writer) int {
	state := sys.install(sandboxMode)
	applyProfile(sys.getenv, sys.setProcs, sys.setLimit, sys.setGC, sys.writeOOM, stderr)
	return run(args, stdout, stderr, sys.build, func(out, errOut io.Writer) int { return sys.daemon(state, out, errOut) }, func(asJSON bool, out, errOut io.Writer) int { return sys.status(state, asJSON, out, errOut) }, func(outages bool, out, errOut io.Writer) int { return sys.results(state, outages, out, errOut) }, func(cancel bool, out, errOut io.Writer) int { return sys.speed(state, cancel, out, errOut) }, func(clear bool, out, errOut io.Writer) int { return sys.webPassword(state, clear, out, errOut) })
}

// daemonFunc runs the daemon mode of the build's profile and returns the exit code.
type daemonFunc func(stdout, stderr io.Writer) int

// statusFunc runs the status mode of the build's profile and returns the exit code.
type statusFunc func(asJSON bool, stdout, stderr io.Writer) int

// resultsFunc runs --results (outages false) or --outages of the build's profile.
type resultsFunc func(outages bool, stdout, stderr io.Writer) int

// speedFunc runs --speedtest (cancel false) or --speedtest-cancel of the build's profile.
type speedFunc func(cancel bool, stdout, stderr io.Writer) int

// webPasswordFunc runs --web-password (clear false) or --web-password-clear of the profile.
type webPasswordFunc func(clear bool, stdout, stderr io.Writer) int

// modes are the options of one invocation.
type modes struct {
	help, version, daemon, status, json, results, outages, speed, cancel, web, webClear bool
}

// misuse says what is wrong with the combination of options, or nil: --daemon stands alone,
// --status takes only --json, --json needs --status, --results stands alone, and one option
// must be given.
func (m modes) misuse() error {
	n := m.count()
	for _, alone := range []struct {
		on   bool
		name string
	}{{m.results, "--results"}, {m.outages, "--outages"}, {m.speed, "--speedtest"}, {m.cancel, "--speedtest-cancel"}, {m.daemon, "--daemon"},
		{m.web, "--web-password"}, {m.webClear, "--web-password-clear"}} {
		if alone.on && n > 1 {
			return errors.New(alone.name + " takes no other option")
		}
	}
	switch {
	case m.status && (m.help || m.version):
		return errors.New("--status takes no other option but --json")
	case m.json && !m.status:
		return errors.New("--json needs --status")
	case n == 0:
		return errors.New("no option given")
	}
	return nil
}

// count is how many of the options are given; --help and --version count as one, as both
// print and exit.
func (m modes) count() int {
	n := 0
	for _, on := range []bool{m.help || m.version, m.daemon, m.status, m.json, m.results, m.outages, m.speed, m.cancel, m.web, m.webClear} {
		if on {
			n++
		}
	}
	return n
}

// run handles one invocation and returns the exit code. It only writes to stdout and stderr.
//
//nmb:allow-long one flag per option, as the usage lists them
func run(args []string, stdout, stderr io.Writer, read buildinfo.ReadFunc, daemon daemonFunc, status statusFunc, results resultsFunc, speed speedFunc, webPassword webPasswordFunc) int {
	if secretArgs(args) {
		return usageError(stderr, errors.New("--web-password takes no value and no other argument: the password is read from standard input only"))
	}
	fs := flag.NewFlagSet("nmbd", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	help := fs.Bool("help", false, "print the usage and exit")
	short := fs.Bool("h", false, "print the usage and exit")
	version := fs.Bool("version", false, "print the build information and exit")
	asDaemon := fs.Bool("daemon", false, "run as the router daemon")
	asStatus := fs.Bool("status", false, "ask the router daemon for its status")
	asJSON := fs.Bool("json", false, "with --status: the answer as JSON")
	asResults := fs.Bool("results", false, "print the router daemon's speed test rows")
	asOutages := fs.Bool("outages", false, "print the router daemon's outage rows")
	asSpeed := fs.Bool("speedtest", false, "ask the router daemon for a speed test")
	asCancel := fs.Bool("speedtest-cancel", false, "stop the router daemon's speed tests")
	asWeb := fs.Bool("web-password", false, "set the web page's password from standard input")
	asWebClear := fs.Bool("web-password-clear", false, "remove the web page's password")
	if err := fs.Parse(args); err != nil {
		return usageError(stderr, err)
	}
	if fs.NArg() > 0 {
		return usageError(stderr, fmt.Errorf("unexpected argument %q", fs.Arg(0)))
	}
	m := modes{help: *help || *short, version: *version, daemon: *asDaemon, status: *asStatus, json: *asJSON, results: *asResults,
		outages: *asOutages, speed: *asSpeed, cancel: *asCancel, web: *asWeb, webClear: *asWebClear}
	if err := m.misuse(); err != nil {
		return usageError(stderr, err)
	}
	switch {
	case m.daemon:
		return daemon(stdout, stderr)
	case m.status:
		return status(m.json, stdout, stderr)
	case m.results || m.outages:
		return results(m.outages, stdout, stderr)
	case m.speed || m.cancel:
		return speed(m.cancel, stdout, stderr)
	case m.web || m.webClear:
		return webPassword(m.webClear, stdout, stderr)
	case m.help:
		return write(stdout, stderr, usage)
	}
	return printVersion(stdout, stderr, read)
}

// secretArgs: --web-password is given with a value ("--web-password=...") or beside any other
// argument. Then nothing of the arguments may be echoed (it could be the password typed on the
// command line by mistake): the usage error names none of them (brief S-01r R1).
func secretArgs(args []string) bool {
	web := false
	for _, a := range args {
		name := strings.TrimLeft(a, "-")
		if strings.HasPrefix(name, "web-password") {
			if strings.Contains(name, "=") {
				return true
			}
			web = true
		}
	}
	return web && len(args) > 1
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
