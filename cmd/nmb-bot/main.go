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

// notInBuild is the answer for an option the build does not have.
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
