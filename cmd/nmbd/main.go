// Command nmbd is the native NetworkMeasureBox program.
//
// --help and --version print the usage and the build information and do nothing else: they open
// no file or socket and change no setting (roadmap Phase 0, "--help"). --daemon is the router
// daemon of package RT-1043b1 and --status [--json] asks it for its status record (package
// RT-1043b2); --results prints the daemon's speed test rows (package SPD-1) and --outages its
// outage rows (package M-02a); --speedtest asks it
// for a speed test and --speedtest-cancel stops one (package M-04a); --web-password sets the
// password of the read-only web page from standard input and --web-password-clear removes it
// (package S-01r). The usage text is the profile's (usage_router.go, usage_full.go). In the full
// build (package P-10a) --daemon and the clients are wired to the same daemon body on the places
// of a PC or Pi (profile_full.go, internal/fulld); --speedtest-direct, of the full build only,
// runs one LibreSpeed test in the foreground without the daemon (package M-17), for diagnosis.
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
	"nmb/internal/donate"
	"nmb/internal/sandbox"
)

// Exit codes; docs/cli/nmbd.md lists the same.
const (
	exitOK      = 0
	exitFailure = 1
	exitUsage   = 2
)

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
	// speedDirect is --speedtest-direct of the build's profile (package M-17; P-10a): the same.
	speedDirect func(state sandbox.Outcome, stdout, stderr io.Writer) int
	// rtrConsent is --rtr-accept (withdraw false) and --rtr-withdraw of the build's profile
	// (package M-08): the same.
	rtrConsent func(state sandbox.Outcome, withdraw bool, stdout, stderr io.Writer) int
}

// machine is the real system.
func machine() system {
	return withRTR(system{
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
		// the foreground speed test of the full build (package M-17), behind the filter too
		speedDirect: startSpeedDirect,
	})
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
	if code, done := ooklaCommand(state, args, stdout, stderr); done {
		return code
	}
	if code, ok := configEntry(state, args, stdout, stderr); ok {
		return code
	}
	return run(args, stdout, stderr, sys.build, func(out, errOut io.Writer) int { return sys.daemon(state, out, errOut) }, func(asJSON bool, out, errOut io.Writer) int { return sys.status(state, asJSON, out, errOut) }, func(outages bool, out, errOut io.Writer) int { return sys.results(state, outages, out, errOut) }, func(cancel bool, out, errOut io.Writer) int { return sys.speed(state, cancel, out, errOut) }, func(clear bool, out, errOut io.Writer) int { return sys.webPassword(state, clear, out, errOut) }, func(out, errOut io.Writer) int { return sys.speedDirect(state, out, errOut) }, rtrConsentOf(sys, state))
}

// rtrConsentOf is --rtr-accept and --rtr-withdraw of the build, or nil where the build has no
// RTR engine (rtrBuild false: the router build links none of it).
func rtrConsentOf(sys system, state sandbox.Outcome) rtrConsentFunc {
	if !rtrBuild {
		return nil
	}
	return func(withdraw bool, out, errOut io.Writer) int { return sys.rtrConsent(state, withdraw, out, errOut) }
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

// rtrConsentFunc runs --rtr-accept (withdraw false) or --rtr-withdraw of the profile.
type rtrConsentFunc func(withdraw bool, stdout, stderr io.Writer) int

// modes are the options of one invocation.
type modes struct {
	help, version, donate, daemon, status, json, results, outages, speed, cancel, web, webClear, direct, rtrAccept, rtrWithdraw bool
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
		{m.web, "--web-password"}, {m.webClear, "--web-password-clear"}, {m.direct, "--speedtest-direct"},
		{m.rtrAccept, "--rtr-accept"}, {m.rtrWithdraw, "--rtr-withdraw"}, {m.donate, "--donate"}} {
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
	for _, on := range []bool{m.help || m.version, m.donate, m.daemon, m.status, m.json, m.results, m.outages, m.speed, m.cancel, m.web, m.webClear, m.direct, m.rtrAccept, m.rtrWithdraw} {
		if on {
			n++
		}
	}
	return n
}

// run handles one invocation and returns the exit code. It only writes to stdout and stderr.
//
//nmb:allow-long one flag per option, as the usage lists them
func run(args []string, stdout, stderr io.Writer, read buildinfo.ReadFunc, daemon daemonFunc, status statusFunc, results resultsFunc, speed speedFunc, webPassword webPasswordFunc, direct daemonFunc, rtrConsent rtrConsentFunc) int {
	if secretArgs(args) {
		return usageError(stderr, errors.New("--web-password takes no value and no other argument: the password is read from standard input only"))
	}
	fs := flag.NewFlagSet("nmbd", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	help := fs.Bool("help", false, "print the usage and exit")
	short := fs.Bool("h", false, "print the usage and exit")
	version := fs.Bool("version", false, "print the build information and exit")
	asDonate := fs.Bool("donate", false, "print the project's donation addresses and exit")
	asDaemon := fs.Bool("daemon", false, "run as the router daemon")
	asStatus := fs.Bool("status", false, "ask the router daemon for its status")
	asJSON := fs.Bool("json", false, "with --status: the answer as JSON")
	asResults := fs.Bool("results", false, "print the router daemon's speed test rows")
	asOutages := fs.Bool("outages", false, "print the router daemon's outage rows")
	asSpeed := fs.Bool("speedtest", false, "ask the router daemon for a speed test")
	asCancel := fs.Bool("speedtest-cancel", false, "stop the router daemon's speed tests")
	asWeb := fs.Bool("web-password", false, "set the web page's password from standard input")
	asWebClear := fs.Bool("web-password-clear", false, "remove the web page's password")
	asDirect := fs.Bool("speedtest-direct", false, "run one speed test in the foreground, without the daemon")
	asRTRAccept, asRTRWithdraw := new(bool), new(bool)
	if rtrBuild {
		asRTRAccept = fs.Bool("rtr-accept", false, "accept RTR-NetTest's terms for this box")
		asRTRWithdraw = fs.Bool("rtr-withdraw", false, "withdraw the acceptance of RTR-NetTest's terms")
	}
	if err := fs.Parse(args); err != nil {
		return usageError(stderr, err)
	}
	if fs.NArg() > 0 {
		return usageError(stderr, fmt.Errorf("unexpected argument %q", fs.Arg(0)))
	}
	m := modes{help: *help || *short, version: *version, donate: *asDonate, daemon: *asDaemon, status: *asStatus, json: *asJSON, results: *asResults,
		outages: *asOutages, speed: *asSpeed, cancel: *asCancel, web: *asWeb, webClear: *asWebClear, direct: *asDirect,
		rtrAccept: *asRTRAccept, rtrWithdraw: *asRTRWithdraw}
	if err := m.misuse(); err != nil {
		return usageError(stderr, err)
	}
	return m.dispatch(stdout, stderr, read, daemon, status, results, speed, webPassword, direct, rtrConsent)
}

// dispatch runs the one mode the options name.
func (m modes) dispatch(stdout, stderr io.Writer, read buildinfo.ReadFunc, daemon daemonFunc, status statusFunc, results resultsFunc, speed speedFunc, webPassword webPasswordFunc, direct daemonFunc, rtrConsent rtrConsentFunc) int {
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
	case m.direct:
		return direct(stdout, stderr)
	case m.rtrAccept || m.rtrWithdraw:
		return rtrConsent(m.rtrWithdraw, stdout, stderr)
	case m.help:
		return write(stdout, stderr, usage)
	case m.donate:
		return write(stdout, stderr, donateText())
	}
	return printVersion(stdout, stderr, read)
}

// donateText is --donate's output: Python's "nmb-cli donate" (package SUPPORT), the addresses
// from internal/donate.
func donateText() string {
	return "Support the project: NetworkMeasureBox is free and open source; a donation keeps the work going.\n" +
		"Send only the coin of the network shown, and check the address after pasting.\n\n" + donate.PlainText("  ") + "\n"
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
