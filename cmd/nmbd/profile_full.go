//go:build !router

package main

// The full profile (Pi, x86-64, ARM boxes; package P-10a): the Go runtime defaults stay as they
// are, and --daemon, --status, --results, --outages and --web-password are the same daemon body
// and clients as the router's (package routerd), given the full profile's places and parts by
// internal/fulld.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"nmb/internal/addons/check"
	"os"
	"strings"

	"nmb/internal/clock"
	"nmb/internal/fulld"
	"nmb/internal/routerd"
	"nmb/internal/sandbox"
	"nmb/internal/speed/general"
	"nmb/internal/web/login"
)

const profileName = fulld.ProfileName

// sandboxMode: the general build asks for its seccomp filter, as the router build does (package
// P-10a-1; owner decision of 2026-12-02, which reverses the answer to Q-A3-1 of 2026-11-19 and
// decides brief P-10a B1, question Q1). internal/sandbox has the allow lists of linux/amd64,
// linux/arm64 and linux/arm. The daemon body is entered only with the proof of an installed
// filter (routerd.Run): where the kernel cannot install it (no seccomp, or another
// architecture) --daemon and the clients below refuse with one line and exit code 1. Nothing
// here leads around that.
const sandboxMode = sandbox.On

func applyProfile(func(string) string, func(int) int, func(int64) int64, func(int) int, func(string) error, io.Writer) {
}

// startDaemon is --daemon of the full build: the same three statements as the router's.
// sandbox.Require is called before anything is opened, read or written; any state but Installed
// is one line on stderr and exit code 1. The places and the daemon's parts are looked up behind
// the proof only (they are arguments of routerd.Run).
func startDaemon(state sandbox.Outcome, stdout, stderr io.Writer) int {
	proof, err := sandbox.Require(state)
	if err != nil {
		return routerd.RefuseStart(clock.New(nil, nil), stderr, err)
	}
	return routerd.Run(proof, fulld.WithSignals(fulld.Deps(fulld.System(), stdout, stderr)))
}

// startStatus is --status of the full build: the same three statements.
func startStatus(state sandbox.Outcome, asJSON bool, stdout, stderr io.Writer) int {
	proof, err := sandbox.Require(state)
	if err != nil {
		return routerd.RefuseStart(clock.New(nil, nil), stderr, err)
	}
	return routerd.Status(proof, fulld.StatusDeps(fulld.System(), asJSON, stdout, stderr))
}

// startResults is --results and --outages of the full build: the same three statements.
func startResults(state sandbox.Outcome, outages bool, stdout, stderr io.Writer) int {
	proof, err := sandbox.Require(state)
	if err != nil {
		return routerd.RefuseStart(clock.New(nil, nil), stderr, err)
	}
	return routerd.Results(proof, fulld.ResultsDeps(fulld.System(), outages, stdout, stderr))
}

// startSpeedTest is --speedtest and --speedtest-cancel of the full build (owner decision of
// 2026-12-02): the same three statements with routerd.SpeedTest. It asks the running service
// for a person's test (or to stop its tests): the service's engine, its cap and its
// one-at-a-time rule apply, and the result is stored.
func startSpeedTest(state sandbox.Outcome, cancel bool, stdout, stderr io.Writer) int {
	proof, err := sandbox.Require(state)
	if err != nil {
		return routerd.RefuseStart(clock.New(nil, nil), stderr, err)
	}
	return routerd.SpeedTest(proof, fulld.SpeedTestDeps(fulld.System(), cancel, stdout, stderr))
}

// startSpeedDirect is --speedtest-direct: one speed test in the foreground with this build's
// engines (LibreSpeed, package M-17), without the service, for diagnosis; nothing is stored and
// the service's cap does not count it. It is no way around the fence: the same Require and
// refusal as every other mode come first, so it runs under the filter or not at all. The run is
// general.Main, named here and nowhere else (TestFullSpeedDirectRunsGeneralMain).
func startSpeedDirect(state sandbox.Outcome, stdout, stderr io.Writer) int {
	_, err := sandbox.Require(state)
	if err != nil {
		return routerd.RefuseStart(clock.New(nil, nil), stderr, err)
	}
	return general.Main(stdout, stderr)
}

// startWebPassword is --web-password and --web-password-clear of the full build (package
// S-01r): the same Require and refusal, then the login's client on standard input.
func startWebPassword(state sandbox.Outcome, clear bool, stdout, stderr io.Writer) int {
	_, err := sandbox.Require(state)
	if err != nil {
		return routerd.RefuseStart(clock.New(nil, nil), stderr, err)
	}
	return setWebPassword(fulld.System(), os.Stdin, clear, stdout, stderr)
}

// setWebPassword is the client of internal/web/login on in (standard input), reached behind the
// filter only (startWebPassword). It prints "web-login: set" (or "cleared") or a refusal code,
// never a byte of the password. A password is set only when the daemon's user is known (the
// file's group is that user's): otherwise the refusal is the reason fulld.System found, and
// nothing is opened. Clearing removes root's own file whoever the daemon's user is.
//
// Package S-01h D3 (general build): setting also removes the daemon's own file
// (/var/lib/nmbd/web-login, written from the web page), and clearing removes both, which
// returns the box to the factory login admin/admin with the forced change: the documented
// "forgot my password" path, root over ssh only.
func setWebPassword(p fulld.Places, in *os.File, clear bool, stdout, stderr io.Writer) int {
	d := fulld.WebPassword(p, in)
	reason, done := p.Reason, "set"
	switch {
	case clear:
		reason, done = login.ClearAll(d, p.OwnWebLogin()), "cleared"
	case p.Known:
		reason = login.SetRoot(d, p.OwnWebLogin())
	case reason == "":
		reason = fulld.ReasonNoUser
	}
	if reason != "" {
		_, _ = fmt.Fprintf(stderr, "web-login: refused: %s\n", reason)
		return exitFailure
	}
	return write(stdout, stderr, "web-login: "+done+"\n")
}

// rtrBuild: the full build has the RTR engine and its consent commands (package M-08).
const rtrBuild = true

// withRTR adds the consent command of the full build: RTR's terms, root only.
func withRTR(s system) system {
	s.rtrConsent = startRTRConsent
	return s
}

// startRTRConsent is --rtr-accept and --rtr-withdraw (package M-08; owner, 2026-12-03): behind
// the same Require, then fulld.RTRConsent as the caller (root only). The daemon reads the files
// at its next RTR run; no restart.
func startRTRConsent(state sandbox.Outcome, withdraw bool, stdout, stderr io.Writer) int {
	_, err := sandbox.Require(state)
	if err != nil {
		return routerd.RefuseStart(clock.New(nil, nil), stderr, err)
	}
	return fulld.RTRConsentSystem(withdraw, stdout, stderr)
}

// The Ookla commands of the full build (package M-10; owner, 2026-12-03), each alone.
func ooklaFlags() map[string]string {
	return map[string]string{"--ookla-accept": "accept", "--ookla-withdraw": "withdraw", "--ookla-install": "install"}
}

// ooklaCommand runs --ookla-accept, --ookla-withdraw or --ookla-install when args name one
// (done true); anything else is run's. Behind the same Require, then fulld.OoklaCommand as the
// caller (root only). The router build's ooklaCommand is a constant "not mine".
func ooklaCommand(state sandbox.Outcome, args []string, stdout, stderr io.Writer) (int, bool) {
	named, flags := false, ooklaFlags()
	for _, a := range args {
		if _, ok := flags[a]; ok {
			named = true
		}
	}
	if !named {
		return 0, false
	}
	if len(args) != 1 {
		return usageError(stderr, fmt.Errorf("%s takes no other option", args[0])), true
	}
	if _, err := sandbox.Require(state); err != nil {
		return routerd.RefuseStart(clock.New(nil, nil), stderr, err), true
	}
	return fulld.OoklaCommandSystem(flags[args[0]], stdout, stderr), true
}

// configEntry runs a settings or mode command when args name one (ok true), behind the same Require and
// refusal as every other command.
func configEntry(state sandbox.Outcome, args []string, stdout, stderr io.Writer) (int, bool) {
	if code, ok := toolEntry(state, args, stdout, stderr); ok {
		return code, true
	}
	if namesMode(args) {
		return modeEntry(state, args, stdout, stderr), true
	}
	if namesWifi(args) {
		return wifiEntry(state, args, stdout, stderr), true
	}
	if namesUpdate(args) {
		return updateEntry(state, args, os.Stdin, stdout, stderr), true
	}
	if len(args) > 0 && args[0] == "--tailscale-key-login" { // TS-INSTALL: root, alone
		return tailscaleKeyEntry(state, args, stdout, stderr), true
	}
	if !namesConfig(args) {
		return 0, false
	}
	op, arg, err := parseConfig(args)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "nmbd: %v\n\n%s", err, usage)
		return exitUsage, true
	}
	return startConfig(state, op, arg, stdout, stderr), true
}

// tailscaleKeyEntry is --tailscale-key-login, alone and behind the same Require.
func tailscaleKeyEntry(state sandbox.Outcome, args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		return usageError(stderr, errors.New("--tailscale-key-login takes no other option"))
	}
	if _, err := sandbox.Require(state); err != nil {
		return routerd.RefuseStart(clock.New(nil, nil), stderr, err)
	}
	return fulld.TailscaleKeySystem(stdout, stderr)
}

// toolEntry runs the one-off tools (donation, Python import, add-on check, self-test, report check)
// when args name one (ok true).
func toolEntry(state sandbox.Outcome, args []string, stdout, stderr io.Writer) (int, bool) {
	if code, ok := donateEntry(args, stdout, stderr); ok {
		return code, true
	}
	if len(args) > 0 && (args[0] == "--import-python" || strings.HasPrefix(args[0], "--import-python=")) {
		return importPython(state, args, stdout, stderr), true
	}
	if len(args) == 1 && args[0] == "--addon-check" { // package P-09s: started by nmb-addon-check.socket only
		return addonCheck(state, os.Stdin, stdout, stderr), true
	}
	if len(args) == 1 && args[0] == "--selftest" { // package G6: read-only checks, root's CLI
		return selftest(state, stdout, stderr), true
	}
	if len(args) > 0 && args[0] == "--verify-report" { // brief R-03 B4: no privilege, files only
		return fulld.VerifyReport(args[1:], stdout, stderr), true
	}
	return 0, false
}

// importPython is --import-python <file> (package C-02c): the one-time import of a Python NMB
// database, root only, alone, behind the same Require.
func importPython(state sandbox.Outcome, args []string, stdout, stderr io.Writer) int {
	path, given := strings.CutPrefix(args[0], "--import-python=")
	switch {
	case given && len(args) == 1 && path != "":
	case !given && len(args) == 2 && args[1] != "" && !strings.HasPrefix(args[1], "-"):
		path = args[1]
	default:
		return usageError(stderr, errors.New("--import-python takes one file and no other option"))
	}
	if _, err := sandbox.Require(state); err != nil {
		return routerd.RefuseStart(clock.New(nil, nil), stderr, err)
	}
	return fulld.ImportPythonSystem(path, stdout, stderr)
}

// modeEntry is --mode and --mode-confirm (package N-03 part 3), behind the same Require.
func modeEntry(state sandbox.Outcome, args []string, stdout, stderr io.Writer) int {
	a, err := parseMode(args)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "nmbd: %v\n\n%s", err, usage)
		return exitUsage
	}
	if _, err := sandbox.Require(state); err != nil {
		return routerd.RefuseStart(clock.New(nil, nil), stderr, err)
	}
	return fulld.ModeSystem(a, stdout, stderr)
}

// wifiEntry is --wifi (brief N-07), behind the same Require.
func wifiEntry(state sandbox.Outcome, args []string, stdout, stderr io.Writer) int {
	verb, err := parseWifi(args)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "nmbd: %v\n\n%s", err, usage)
		return exitUsage
	}
	if _, err := sandbox.Require(state); err != nil {
		return routerd.RefuseStart(clock.New(nil, nil), stderr, err)
	}
	return fulld.WifiSystem(verb, stdout, stderr)
}

// startConfig is --config-list, --config-get and --config-set (package SETTINGS-ALL): behind
// the same Require, then fulld.ConfigSystem as the caller (root only).
func startConfig(state sandbox.Outcome, op fulld.ConfigOp, arg string, stdout, stderr io.Writer) int {
	_, err := sandbox.Require(state)
	if err != nil {
		return routerd.RefuseStart(clock.New(nil, nil), stderr, err)
	}
	return fulld.ConfigSystem(op, arg, stdout, stderr)
}

// The update commands of the full build (package P-02): --update-check, and --update-apply with
// an optional --yes; root only, nothing else on the line. Nothing is fetched without them.

func namesUpdate(args []string) bool {
	return len(args) > 0 && (args[0] == "--update-check" || args[0] == "--update-apply")
}

func parseUpdate(args []string) (fulld.UpdateOp, bool, error) {
	switch strings.Join(args, " ") {
	case "--update-check":
		return fulld.UpdateCheck, false, nil
	case "--update-apply":
		return fulld.UpdateApply, false, nil
	case "--update-apply --yes":
		return fulld.UpdateApply, true, nil
	}
	return 0, false, errors.New("--update-check takes no other option; --update-apply takes only --yes")
}

// updateEntry runs an update command behind the same Require as every other command.
func updateEntry(state sandbox.Outcome, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	op, yes, err := parseUpdate(args)
	if err != nil {
		return usageError(stderr, err)
	}
	if _, err := sandbox.Require(state); err != nil {
		return routerd.RefuseStart(clock.New(nil, nil), stderr, err)
	}
	return fulld.UpdateSystem(op, yes, rootCall(), stdin, stdout, stderr)
}

// rootCall asks the daemon one verb as root's CLI over the control socket.
func rootCall() func(ctx context.Context, verb string, out any) error {
	clk, folder := clock.New(nil, nil), fulld.System().Folder()
	return func(ctx context.Context, verb string, out any) error {
		return routerd.CallRoot(ctx, clk, folder, verb, struct{}{}, out)
	}
}

// addonCheck is --addon-check (package P-09s): one add-on file on standard input, the verdict
// on standard output, behind the same Require as every other command (the checker runs under
// nmbd's own filter, inside the sandbox of nmb-addon-check@.service).
func addonCheck(state sandbox.Outcome, in io.Reader, stdout, stderr io.Writer) int {
	if _, err := sandbox.Require(state); err != nil {
		return routerd.RefuseStart(clock.New(nil, nil), stderr, err)
	}
	return check.Run(in, stdout)
}

// selftest is --selftest (package G6): the read-only checks of the daemon and of the
// maintenance helper's audit, behind the same Require as every other command.
func selftest(state sandbox.Outcome, stdout, stderr io.Writer) int {
	if _, err := sandbox.Require(state); err != nil {
		return routerd.RefuseStart(clock.New(nil, nil), stderr, err)
	}
	return fulld.SelftestSystem(rootCall(), stdout)
}
