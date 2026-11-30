// Command nmb-bot is the Telegram bot of the router build of NetworkMeasureBox (package
// RT-BOT-1, step a): a program of its own beside nmbd, with its own user, that sends a message
// when the line went down, when it came back, and when a speed test finished. It takes no
// command from Telegram, listens on nothing and changes no setting.
//
// It is built with GOFIPS140=certified (tools/router/bot/build.sh): only the frozen crypto
// module is free of the 32 MiB zero-filled array the default one brings (brief section 4). The
// directive below keeps the program out of FIPS mode all the same: no start-up self-tests, the
// normal TLS suites.
//
// The token is read from a root-only file. It is never an argument, never an environment
// variable (this program reads none) and never printed.

//go:debug fips140=off
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"runtime/debug"

	"nmb/internal/buildinfo"
)

// Exit codes; docs/cli/nmb-bot.md lists the same.
const (
	exitOK      = 0
	exitFailure = 1
	exitUsage   = 2
)

// usage is the --help text. docs/cli/nmb-bot.md carries the same text; a test keeps them equal.
const usage = `Usage: nmb-bot --help | --version | --daemon | --set-secret | --clear-secret
               | --pair | --check

nmb-bot is the Telegram bot of the NetworkMeasureBox router build: it sends
a message when the line went down, when it is back, and when a speed test
finished. It takes no command from Telegram and listens on nothing.
--help and --version change nothing and need no root. Every other option
is of the router build only, needs root and takes no other option and no
value.

Options:
  -h, --help      print this text and exit
  --version       print the build information and exit
  --daemon        run as the bot (started by the init script, not by hand).
                  Without "[telegram] enabled = true" in the settings it does
                  nothing and exits. It reads /etc/nmb/bot-secret as root,
                  then becomes user nmbbot for good and installs its
                  seccomp filter before it opens a socket. Every 15 s it
                  asks nmbd for its status record; it sends only while
                  the clock is set, the line is not down and no speed test
                  runs. It writes log lines to standard output.
  --set-secret    read the secret file's lines from standard input and
                  store them in /etc/nmb/bot-secret (root:root, 0600).
                  Never an argument, never a terminal: pipe them. Lines:
                    token = <the bot's token>
                    chat_ids = <id>[,<id>...]   (1 to 4; see --pair)
                    language = en|hu|de|fr|uk|es|it|pt|pt_br|ro|zh
                    name = <what messages call the box, 1 to 24 letters,
                            digits, spaces, "-" and "_">
                    notify_speed = all|failed|none
                  Only token is required to store the file; the bot runs
                  once chat_ids is there too. It prints "bot-secret: set";
                  the bot reads the file at its next start.
  --clear-secret  remove /etc/nmb/bot-secret
  --pair          with the stored token, ask Telegram once who wrote to the
                  bot in a private chat and print "id <number> seen <n> s
                  ago" for each, and nothing else of any message. It
                  stores nothing. Write to the bot from the phone first.
  --check         send one fixed test message to each listed id and print
                  "sent <n> of <m>"

Exit status: 0 for --help, --version, a bot stopped by SIGTERM or SIGINT,
a bot that is switched off or has no usable secret file (one log line says
why), --set-secret and --clear-secret when the file was written or removed,
--pair when Telegram answered, --check when every listed id took the
message; 2 for any other use; 1 when the output cannot be written, a
command was refused (its reason code on stderr), the bot could not give up
root or install its filter, or --check did not reach every id; 70 after a
panic.
`

func main() {
	os.Exit(entry(machine(), os.Args[1:], os.Stdout, os.Stderr))
}

// command runs one mode of the build's profile and returns the exit code.
type command func(stdout, stderr io.Writer) int

// system is everything entry takes from the build's profile and the machine; the tests hand it
// recorders.
type system struct {
	build       buildinfo.ReadFunc
	daemon      command
	setSecret   command
	clearSecret command
	pair        command
	check       command
}

// machine is the real system.
func machine() system {
	return system{build: debug.ReadBuildInfo, daemon: startDaemon, setSecret: startSetSecret, clearSecret: startClearSecret,
		pair: startPair, check: startCheck}
}

// errUse is the one usage error. It names no argument: an argument that is not an option of
// this program may be a token typed on the command line by mistake, and is never echoed,
// stored or used (brief B-R03).
var errUse = errors.New("exactly one option, and nothing else; the secret is read from standard input only")

// entry is the whole program: exactly one argument, and it must be one of the options.
func entry(sys system, args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		return usageError(stderr)
	}
	modes := map[string]command{"--daemon": sys.daemon, "--set-secret": sys.setSecret, "--clear-secret": sys.clearSecret,
		"--pair": sys.pair, "--check": sys.check}
	switch arg := args[0]; arg {
	case "-h", "--help", "-help":
		return write(stdout, stderr, usage)
	case "--version", "-version":
		return printVersion(stdout, stderr, sys.build)
	default:
		if run, ok := modes[arg]; ok && run != nil {
			return run(stdout, stderr)
		}
	}
	return usageError(stderr)
}

func usageError(stderr io.Writer) int {
	_, _ = fmt.Fprintf(stderr, "nmb-bot: %v\n\n%s", errUse, usage)
	return exitUsage
}

// notInBuild is the answer of a build without the bot (every build but the router's).
func notInBuild(option string, stderr io.Writer) int {
	_, _ = fmt.Fprintf(stderr, "nmb-bot: %s is not available in this build\n", option)
	return exitUsage
}

func printVersion(stdout, stderr io.Writer, read buildinfo.ReadFunc) int {
	fields, err := buildinfo.Read(read)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "nmb-bot: %v\n", err)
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
		_, _ = fmt.Fprintf(stderr, "nmb-bot: writing output: %v\n", err)
		return exitFailure
	}
	return exitOK
}
