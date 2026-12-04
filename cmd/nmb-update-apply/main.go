//go:build !router

// Command nmb-update-apply is the root helper of the software update (package P-02,
// docs/briefs/P-02.md 3). nmb-update.path starts it (through nmb-update.service) when nmbd's
// staging folder holds "ready". It takes no arguments and trusts nothing nmbd checked: it
// verifies the release signature and the binary's SHA-256 itself, runs the new binary's
// --version as nobody, keeps the installed nmbd as nmbd.previous beside it, renames the new
// binary over it, restarts nmbd and puts the previous binary back when nmbd is not healthy
// within 90 s. The installed binary is the one nmbd.service's ExecStart names, and only when it
// is on the fixed list allowedBins (the Pi: /usr/bin; an ostree laptop: /usr/local/bin).
package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"nmb/internal/clock"
	obslog "nmb/internal/obs/log"
	"nmb/internal/obs/svclog"
	"nmb/internal/update"
)

const (
	stageDir   = "/var/lib/nmbd/update"
	systemctl  = "/usr/bin/systemctl"
	unit       = "nmbd.service"
	nobody     = 65534
	runTimeout = 30 * time.Second
)

// allowedBins are the only places the helper writes nmbd to.
var allowedBins = []string{"/usr/bin/nmbd", "/usr/local/bin/nmbd"}

func main() {
	if len(os.Args) != 1 {
		fmt.Fprintln(os.Stderr, "nmb-update-apply: takes no argument")
		os.Exit(2)
	}
	if os.Geteuid() != 0 {
		fmt.Fprintln(os.Stderr, "nmb-update-apply: must run as root")
		os.Exit(1)
	}
	clk := clock.New(nil, nil)
	ctx := context.Background()
	out, err := run(ctx, false, systemctl, "show", "-p", "ExecStart", "--value", unit)
	binPath := ""
	if err == nil {
		binPath = execPath(out)
	}
	if binPath == "" {
		fmt.Fprintln(os.Stderr, "nmb-update-apply: nmbd.service's ExecStart is not one of", allowedBins)
		os.Exit(1)
	}
	in, err := installed(ctx, binPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "nmb-update-apply: installed version: %v\n", err)
	}
	logOut, closeLog := openLog(clk)
	a := &update.Applier{StageDir: stageDir, Bin: binPath, Keys: update.Keys(), Arch: runtime.GOARCH, Installed: in,
		SelfTest: selfTest, Restart: restart, Healthy: func(ctx context.Context, commit string) bool { return healthy(ctx, binPath, commit) }, Sleep: clk.Sleep, Now: clk.Wall, Log: logOut}
	err = a.Apply(ctx)
	if err != nil {
		_, _ = fmt.Fprintf(logOut, "nmb-update: apply refused: %v\n", err)
	}
	closeLog() // the ring's lines are written by the log's own goroutine: flush before the exit
	if err != nil {
		fmt.Fprintf(os.Stderr, "nmb-update-apply: %v\n", err)
		os.Exit(1)
	}
}

// openLog: the journal (stdout) and the ring file nmbd's Logs page reads (package SMALLGAPS a).
// The ring gets svclog's lines, scrubbed when written; without the structured log only the
// journal is written.
func openLog(clk clock.Clock) (io.Writer, func()) {
	return openLogIn(clk, stageDir, os.Stdout)
}

func openLogIn(clk clock.Clock, dir string, journal io.Writer) (io.Writer, func()) {
	lg, err := svclog.Open(obslog.CompUpdate(), svclog.Options{Clock: clk, Out: &update.LogRing{Dir: dir}})
	if err != nil {
		return journal, func() {}
	}
	return io.MultiWriter(journal, lg.TextWriter("nmb-update: ")), lg.Close
}

// run runs a fixed program with a fixed argument list, no shell, an empty environment.
func run(ctx context.Context, asNobody bool, prog string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, runTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, prog, args...) // #nosec G204 -- fixed absolute programs and arguments
	cmd.Env, cmd.Dir = []string{}, "/"
	if asNobody {
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: nobody, Gid: nobody}}
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	return out.Bytes(), err
}

// versionOf reads revision and commit-time of a binary's --version, run as nobody.
func versionOf(ctx context.Context, path string) (update.Installed, error) {
	out, err := run(ctx, true, path, "--version")
	if err != nil {
		return update.Installed{}, err
	}
	return parseVersion(out)
}

// parseVersion reads the revision and commit-time lines of nmbd --version.
func parseVersion(out []byte) (update.Installed, error) {
	var in update.Installed
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		k, v, _ := strings.Cut(sc.Text(), ": ")
		switch k {
		case "revision":
			in.Commit = v
		case "commit-time":
			in.Time, _ = time.Parse(time.RFC3339, v)
		}
	}
	if in.Commit == "" || in.Time.IsZero() {
		return in, errors.New("no revision in --version")
	}
	return in, nil
}

func installed(ctx context.Context, path string) (update.Installed, error) {
	return versionOf(ctx, path)
}

// selfTest: the new binary runs unprivileged and names the signed commit.
func selfTest(ctx context.Context, path, commit string) error {
	in, err := versionOf(ctx, path)
	if err != nil {
		return err
	}
	if in.Commit != commit {
		return fmt.Errorf("it reports commit %s", in.Commit)
	}
	return nil
}

// restart clears a start limit first: a new nmbd that failed fast hits StartLimitBurst, and a
// plain restart of the rollback would then be refused.
func restart(ctx context.Context) error {
	_, _ = run(ctx, false, systemctl, "reset-failed", unit)
	_, err := run(ctx, false, systemctl, "restart", unit)
	return err
}

// healthy: the unit is active, the daemon answers --status, and the installed binary is the
// new commit.
func healthy(ctx context.Context, binPath, commit string) bool {
	if _, err := run(ctx, false, systemctl, "is-active", "--quiet", unit); err != nil {
		return false
	}
	if _, err := run(ctx, false, binPath, "--status"); err != nil {
		return false
	}
	in, err := versionOf(ctx, binPath)
	return err == nil && in.Commit == commit
}

// execPath is the program of `systemctl show -p ExecStart --value` ("{ path=/usr/bin/nmbd ;
// argv[]=... }"), when it is one of allowedBins; "" otherwise.
func execPath(out []byte) string {
	fields := strings.Fields(string(out))
	for _, f := range fields {
		if p, ok := strings.CutPrefix(f, "path="); ok {
			if slices.Contains(allowedBins, p) {
				return p
			}
			return ""
		}
	}
	return ""
}
