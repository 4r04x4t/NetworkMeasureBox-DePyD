//go:build !router

package main

import (
	"context"
	"io"
	"nmb/internal/bot/wglink"
	"nmb/internal/wg/ctlproto"
	"os"
	"os/signal"
	"runtime/debug"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"nmb/internal/bot"
	"nmb/internal/bot/general"
	"nmb/internal/bot/nmbdctl"
	"nmb/internal/bot/nmbdlink"
	"nmb/internal/bot/secret"
	"nmb/internal/bot/tgapi"
	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/sandbox"
	"nmb/internal/statefile"
)

// The general profile of the bot (package S-11g): nmb-bot.service on a PC or a Raspberry Pi.
// The service runs under its own user (packaging/sysusers.d/nmb-bot.conf) with nmbd's group
// as a supplementary group, which lets it enter nmbd's run folder and connect to its socket;
// nmbd's peer table gives that user the component bot. The paths are constants.

// The root-owned secret file, the folder of the copy systemd hands to the service
// (LoadCredential=; systemd.exec(5): $CREDENTIALS_DIRECTORY is /run/credentials/<unit>; the
// path is fixed here so that the program reads no variable), nmbd's user.
const (
	secretPath     = "/etc/nmb/bot-secret" // #nosec G101 -- the secret file's path, not the secret
	credentialsDir = "/run/credentials/nmb-bot.service"
	passwdPath     = "/etc/passwd"
	passwdMax      = 1 << 20
	nmbdUser       = "nmbd"
	rootUID        = 0
	// confFolder holds root's nmb.conf ([telegram] summary_hour).
	confFolder = "/etc/nmb"
)

// The service's state folder (StateDirectory=nmb-bot, 0700): the chats' languages.
const (
	stateRoot = "/var/lib"
	stateName = "nmb-bot"
	stateMode = 0o700
	langMode  = 0o600
)

// nmbd's run folder (internal/fulld: /run root's, /run/nmbd nmbd's with mode 0750).
const (
	runRoot = "/run"
	runName = "nmbd"
	runMode = 0o750
)

// userAgent is the bot's own user agent.
const userAgent = "NetworkMeasureBox-bot"

// refuse writes the refusal's code and gives exitFailure.
func refuse(stderr io.Writer, reason string) int {
	_, _ = io.WriteString(stderr, "nmb-bot: refused: "+reason+"\n")
	return exitFailure
}

func startDaemon(stdout, stderr io.Writer) int {
	if os.Geteuid() == rootUID {
		return refuse(stderr, "root")
	}
	clk := clock.New(nmbdlink.NewBootSource(), nil)
	log := bot.NewLogger(stdout, clk, os.Getpid())
	set, why := general.ReadCredential(credentialsDir, uint32(os.Geteuid())) // #nosec G115 -- a uid is never negative
	if why == "" {
		why = set.Usable()
	}
	if why != "" {
		set.Token.Wipe()
		log.Emit(bot.LevelWarn, bot.EventRefused, bot.Code("reason", string(why)))
		return exitOK
	}
	nmbd, ok := nmbdUID()
	if !ok {
		return startFailed(log, &set, "no_user_nmbd")
	}
	logOut, serveLog := openLogSocket(stdout, clk, nmbd, botRunDir, botLogSocket)
	log = bot.NewLogger(logOut, clk, os.Getpid())
	if lock() != nil {
		return startFailed(log, &set, "no_seccomp_filter")
	}
	go serveLog(context.Background())
	link := nmbdctl.Link{Clock: clk, Folder: nmbdlink.Folder{
		Root:     runRoot,
		RootRule: statefile.DirRule{UID: rootUID, GID: statefile.AnyGroup},
		Name:     runName,
		Rule:     statefile.DirRule{UID: nmbd, GID: statefile.AnyGroup, Mode: runMode},
	}}
	hour, source := general.ReadSummaryHour(speedconf.Source{Folder: confFolder, Owner: rootUID})
	log.Emit(bot.LevelInfo, general.EventSummaryHour, bot.Count("hour", int64(hour)), bot.Code("source", source))
	daily, dailySource := general.ReadDailyReport(speedconf.Source{Folder: confFolder, Owner: rootUID})
	log.Emit(bot.LevelInfo, general.EventDailyReport, bot.Code("enabled", strconv.FormatBool(daily)), bot.Code("source", dailySource))
	started := botSettings(link, log)
	general.Apply(started, &set, &hour, &daily)
	quality := general.DefaultQuality()
	general.ApplyQuality(started, &quality)
	me := uint32(os.Geteuid()) // #nosec G115 -- a uid is never negative
	langs := &general.LangFile{Root: stateRoot, RootRule: statefile.DirRule{UID: rootUID, GID: statefile.AnyGroup},
		Name: stateName, Rule: statefile.DirRule{UID: me, GID: statefile.AnyGroup, Mode: stateMode},
		File: statefile.FileRule{UID: me, GID: statefile.AnyGroup, Mode: langMode}, Owners: set.ChatIDs}
	langs.Load()
	api := tgapi.New(clk, set.Token, userAgent)
	return general.Run(general.Deps{Clock: clk, API: api, Nmbd: link, Settings: set, Log: log,
		Stop: stopSignals(), Pace: general.DefaultPace(), Location: time.Local, FreeMemory: debug.FreeOSMemory,
		SummaryHour: hour, DailyReport: daily, BotSettings: link.BotSettings, Started: started, Languages: langs, VPN: wglink.Link{Path: ctlproto.SocketPath, Now: clk.Wall}, Photos: api, Tailscale: general.SystemTSRead(clk),
		Quality: quality, Details: func(ctx context.Context) ([]byte, bool) { return nmbdlink.AskDetails(ctx, clk, link.Folder) },
		Health: link.Health, Services: link.Services})
}

// startFailed wipes the token and logs why the daemon did not start.
func startFailed(log *bot.Logger, set *secret.Settings, reason string) int {
	set.Token.Wipe()
	log.Emit(bot.LevelErr, bot.EventStartFail, bot.Code("reason", reason))
	return exitFailure
}

// nmbdUID is nmbd's uid from the user file.
func nmbdUID() (uint32, bool) {
	f, err := os.Open(passwdPath)
	if err != nil {
		return 0, false
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, passwdMax+1))
	if err != nil || len(data) > passwdMax {
		return 0, false
	}
	return general.LookupUID(data, nmbdUser)
}

// stopSignals: SIGTERM, SIGINT and SIGQUIT stop the bot; SIGHUP and SIGPIPE are taken and
// dropped (a new secret is a restart).
func stopSignals() <-chan os.Signal {
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT, syscall.SIGQUIT)
	signal.Notify(make(chan os.Signal, 1), syscall.SIGHUP, syscall.SIGPIPE)
	return stop
}

// lock installs the seccomp filter (nmbd's filter spec, the general build's numbers).
func lock() error {
	_, err := sandbox.Require(sandbox.Install(sandbox.On))
	return err
}

func startSetSecret(stdout, stderr io.Writer) int {
	if os.Geteuid() != rootUID {
		return refuse(stderr, string(secret.ReasonNotRoot))
	}
	fd := int(os.Stdin.Fd()) // #nosec G115 -- a descriptor fits int
	_, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	in := general.SecretInput{In: os.Stdin, Terminal: err == nil, EchoOff: func() (func(), error) { return echoOff(fd) }}
	return general.SetSecret(in, secret.Owner{UID: rootUID, GID: rootUID}, secretPath, lock, stdout, stderr)
}

// echoOff turns the terminal's echo off and gives the function that puts it back.
func echoOff(fd int) (func(), error) {
	old, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return nil, err
	}
	quiet := *old
	quiet.Lflag &^= unix.ECHO
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, &quiet); err != nil {
		return nil, err
	}
	return func() { _ = unix.IoctlSetTermios(fd, unix.TCSETS, old) }, nil
}

func startClearSecret(stdout, stderr io.Writer) int {
	if os.Geteuid() != rootUID {
		return refuse(stderr, string(secret.ReasonNotRoot))
	}
	return general.ClearSecret(secretPath, lock, stdout, stderr)
}

// --pair and --check of this build (package BOT-WEB): as root, with the root secret file, the
// seccomp filter on before the first call to Telegram. The web page's root helper runs them.
func startPair(stdout, stderr io.Writer) int  { return general.Pair(rootCommand(stdout, stderr)) }
func startCheck(stdout, stderr io.Writer) int { return general.Check(rootCommand(stdout, stderr)) }

// checkTokenMode is --check-token (package BOT-LIVE): the web page's root helper asks Telegram
// (getMe) about a new token on standard input before storing it.
var checkTokenMode command = startCheckToken

// pairCodeMode is --pair-code (package BOT-LIVE): the senders of the owner's one-time code only.
var pairCodeMode command = startPairCode

func startPairCode(stdout, stderr io.Writer) int {
	return general.PairCode(rootCommand(stdout, stderr), os.Stdin)
}

func startCheckToken(stdout, stderr io.Writer) int {
	clk := clock.New(nmbdlink.NewBootSource(), nil)
	return general.CheckToken(general.TokenCheck{In: os.Stdin, Lock: lock,
		API:   func(t secret.Token) general.MeAPI { return tgapi.New(clk, t, userAgent) },
		Clock: clk, Stdout: stdout, Stderr: stderr})
}

func rootCommand(stdout, stderr io.Writer) general.Command {
	clk := clock.New(nmbdlink.NewBootSource(), nil)
	return general.Command{
		Secret: func() (secret.Settings, secret.Reason) {
			if os.Geteuid() != rootUID {
				return secret.Settings{}, secret.ReasonNotRoot
			}
			return secret.Read(secretPath, secret.Owner{UID: rootUID, GID: rootUID})
		},
		Lock:  lock,
		API:   func(t secret.Token) general.CommandAPI { return tgapi.New(clk, t, userAgent) },
		Clock: clk, Stdout: stdout, Stderr: stderr,
	}
}

// botSettings asks nmbd once for the bot's settings set from the web page or the CLI (package
// BOTCONF); without an answer (nmbd not up yet) none: the watch applies them when nmbd answers.
func botSettings(link nmbdctl.Link, log *bot.Logger) map[string]string {
	ctx, cancel := link.Clock.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	vals, err := link.BotSettings(ctx)
	if err != nil {
		log.Emit(bot.LevelWarn, general.EventSettingsChanged, bot.Code("result", "unreachable"))
		return map[string]string{}
	}
	return vals
}
