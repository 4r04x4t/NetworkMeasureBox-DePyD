//go:build router

package main

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/signal"
	"runtime"
	"runtime/debug"
	"syscall"
	"time"

	"nmb/internal/bot"
	"nmb/internal/bot/drop"
	"nmb/internal/bot/nmbdlink"
	"nmb/internal/bot/secret"
	"nmb/internal/bot/tg"
	"nmb/internal/bot/tlsdial"
	"nmb/internal/bot/watch"
	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/sandbox"
	"nmb/internal/statefile"
)

// The router profile of the bot (package RT-BOT-1, brief D2, D3, 5.8). The paths, ids and
// limits are constants: nothing of them comes from an argument, the environment or a file.

// The root-owned files. /etc is kept by sysupgrade (the package's keep list).
const (
	confFolder  = "/etc/nmb"
	secretPath  = "/etc/nmb/bot-secret"
	rootsPath   = "/etc/nmb/bot-roots.pem"
	rootUID     = 0
	rootGID     = 0
	groupOthers = 0o022 // the roots file may not be writable by group or others
)

// User and group nmbbot (the package's postinst makes them), and group nmb, which the bot
// needs to enter nmbd's run folder and to connect to its socket (brief D3).
const (
	botUID = 373
	botGID = 373
	nmbUID = 372
	nmbGID = 372
)

// nmbd's run folder, as nmbd's own profile has it (cmd/nmbd/profile_router.go).
const (
	runRoot     = "/tmp/nmb"
	runRootMode = 0o755
	runName     = "nmbd"
	runMode     = 0o750
)

// Measuring first (B-R18): one P, a soft memory limit of 3 MiB, GOGC 50, and an oom_score_adj
// above nmbd's 500, so that the bot is killed before nmbd when memory runs out.
const (
	maxProcs     = 1
	memoryLimitB = 3 << 20
	gcPercent    = 50
	oomScoreAdj  = "900"
	oomScorePath = "/proc/self/oom_score_adj"
)

// applyProfile sets the runtime's limits, whatever the environment says (this program reads no
// variable; under procd only named variables reach it anyway), and makes time.Local UTC.
func applyProfile() {
	time.Local = time.UTC
	runtime.GOMAXPROCS(maxProcs)
	debug.SetMemoryLimit(memoryLimitB)
	debug.SetGCPercent(gcPercent)
}

// lock holds the proofs of the privilege step.
type lock struct {
	sys     drop.Sys
	dropped drop.Proof
	filter  sandbox.Proof
}

// errLock is every failure of the lock; the reason is not said to anybody but as a code.
var errLock = errors.New("not locked")

// Lock is the privilege step (brief D3, B-R13), in this order: the oom score (as root: after
// the uid change the kernel gives the file to root and the write would be refused), groups,
// gid and uid with their checks (drop.Drop), no_new_privs and the seccomp filter on every
// thread (sandbox.Install, nmbd's own filter spec), the proof that the filter refuses a call
// it must refuse, and what the kernel says of the process afterwards. Any step failing: no
// proof, and the caller ends the start.
func (l *lock) Lock() error {
	_ = os.WriteFile(oomScorePath, []byte(oomScoreAdj), 0) // a refused write keeps the default; the start goes on
	dropped, err := drop.Drop(l.sys, drop.Identity{UID: botUID, GID: botGID, Groups: []int{nmbGID}})
	if err != nil {
		return errLock
	}
	filter, err := sandbox.Require(sandbox.Install(sandbox.On))
	if err != nil || filter.Check() != nil || drop.Sandboxed(l.sys) != nil || dropped.Check(l.sys) != nil {
		return errLock
	}
	l.dropped, l.filter = dropped, filter
	return nil
}

// Check is the guard of every dial: both proofs, asked again.
func (l *lock) Check() error {
	if l.dropped.Check(l.sys) != nil || l.filter.Check() != nil {
		return errLock
	}
	return nil
}

// routerStart wires the bot's commands to the machine.
func routerStart(stdout, stderr io.Writer) bot.Start {
	l := &lock{sys: drop.System()}
	clk := clock.New(nmbdlink.NewBootSource(), nil)
	owner := secret.Owner{UID: rootUID, GID: rootGID}
	return bot.Start{
		Stdout: stdout, Stderr: stderr, Clock: clk, Pid: os.Getpid(), Stop: stopSignals(),
		Conf: func() speedconf.Settings {
			return speedconf.Read(speedconf.Source{Folder: confFolder, Owner: rootUID})
		},
		Secret: func() (secret.Settings, secret.Reason) { return secret.Read(secretPath, owner) },
		RootsFile: func() ([]byte, secret.Reason) {
			return secret.ReadBytes(rootsPath, owner, tlsdial.MaxRootsBytes, groupOthers)
		},
		Lock:    l.Lock,
		Network: func(roots []byte) (tg.DialFunc, error) { return network(clk, l, roots) },
		Status: func(ctx context.Context) (watch.Snapshot, bool) {
			return nmbdlink.Ask(ctx, clk, runFolder())
		},
		FreeMemory: debug.FreeOSMemory,
	}
}

// network makes the guarded dial function: the pinned roots (or the roots file's), TLS to the
// one host, and before each connection the proofs of the lock.
func network(clk clock.Clock, l *lock, roots []byte) (tg.DialFunc, error) {
	pool, _, err := tlsdial.Roots(roots)
	if err != nil {
		return nil, err
	}
	d, err := tlsdial.New(clk, pool, tlsdial.SystemDial())
	if err != nil {
		return nil, err
	}
	return bot.Guard(l.Check, func(ctx context.Context) (net.Conn, tg.Outcome) {
		conn, err := d.Dial(ctx)
		switch {
		case err == nil:
			return conn, tg.OK
		case tlsdial.CodeOf(err) == tlsdial.CodeUntrusted:
			return nil, tg.Untrusted
		}
		return nil, tg.Offline
	}), nil
}

// runFolder is nmbd's run folder: the root root-owned 0755, the daemon's folder nmb:nmb 0750.
func runFolder() nmbdlink.Folder {
	return nmbdlink.Folder{
		Root:     runRoot,
		RootRule: statefile.DirRule{UID: rootUID, GID: statefile.AnyGroup, Mode: runRootMode},
		Name:     runName,
		Rule:     statefile.DirRule{UID: nmbUID, GID: nmbGID, Mode: runMode},
	}
}

// stopSignals asks for the signals (brief 5.3 point 5): SIGTERM, SIGINT and SIGQUIT stop the
// bot (SIGQUIT too, because the Go runtime would otherwise end the process with a dump of
// every goroutine). SIGHUP is ignored (a new secret is a restart, B-R09), and SIGPIPE is taken
// so that a closed stdout does not end the process.
func stopSignals() <-chan os.Signal {
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT, syscall.SIGQUIT)
	// taken and never read: the runtime drops what the full channel cannot take
	signal.Notify(make(chan os.Signal, 1), syscall.SIGHUP, syscall.SIGPIPE)
	return stop
}

func startDaemon(stdout, stderr io.Writer) int {
	applyProfile()
	return bot.Daemon(routerStart(stdout, stderr))
}

// checkTokenMode: --check-token is the general build's web page's (package BOT-LIVE); none here.
var checkTokenMode command

// pairCodeMode: --pair-code is the general build's web page's; none here.
var pairCodeMode command

func startPair(stdout, stderr io.Writer) int {
	applyProfile()
	return bot.Pair(routerStart(stdout, stderr))
}

func startCheck(stdout, stderr io.Writer) int {
	applyProfile()
	return bot.Check(routerStart(stdout, stderr))
}

// secretPlace is the secret file and its owner.
func secretPlace() bot.SecretPlace {
	return bot.SecretPlace{Path: secretPath, Owner: secret.Owner{UID: rootUID, GID: rootGID}}
}

// filtered installs the seccomp filter for the two commands that stay root to write the secret
// file: they open no socket, and under the filter they cannot start a program either.
func filtered(stderr io.Writer) bool {
	if _, err := sandbox.Require(sandbox.Install(sandbox.On)); err != nil {
		_, _ = io.WriteString(stderr, "nmb-bot: refused: no_seccomp_filter\n")
		return false
	}
	return true
}

func startSetSecret(stdout, stderr io.Writer) int {
	if !filtered(stderr) {
		return exitFailure
	}
	st, err := os.Stdin.Stat()
	terminal := err != nil || st.Mode()&os.ModeCharDevice != 0
	return bot.SetSecret(os.Stdin, terminal, secretPlace(), stdout, stderr)
}

func startClearSecret(stdout, stderr io.Writer) int {
	if !filtered(stderr) {
		return exitFailure
	}
	return bot.ClearSecret(secretPlace(), stdout, stderr)
}
