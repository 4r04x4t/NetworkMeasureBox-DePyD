//go:build !router

// Package nmbcli is nmb-cli, the box's command-line program (packages GAPS-LAST and CLI-2).
// It mirrors Python's nmb-cli (nmb/tui/cli.py) where it fits the native build: the status, a
// speed test and its results, the newest result per engine, the outages, the settings, the
// report, the logs, the screens' data, an allow-listed API read, the software update, the
// donation addresses and a numbered menu (the owner excluded the full-screen TUI).
//
// Two ways in, no new privilege:
//   - root uses nmbd's own clients: the control socket for the status, the speed test, the rows
//     and the update (the bodies of nmbd --status, --speedtest, --results, --outages,
//     --update-*), and the settings area of nmbd --config-* (Socket);
//   - any other user reads through the box's web API on 127.0.0.1 with the owner's login, the
//     password on standard input (never an argument or a variable), as Python's CLI read
//     through the API (Web). A change (speed run or cancel, config set, run, update --apply) is
//     root's only.
//
// Colour follows nmbd --status (internal/addons/termcolor: NO_COLOR, no terminal, JSON win).
package nmbcli

import (
	"fmt"
	"io"
	"strings"
)

// Exit codes (docs/cli/nmb-cli.md).
const (
	ExitOK      = 0
	ExitFailure = 1
	ExitUsage   = 2
)

// ConfigOp is one of the settings commands.
type ConfigOp int

// The settings commands (nmbd --config-list, --config-get, --config-set).
const (
	ConfigList ConfigOp = iota
	ConfigGet
	ConfigSet
)

// ReportOptions selects report window, language, and offline/file exports (root).
type ReportOptions struct {
	Window      string
	Lang        string
	HTMLPath    string
	CSVDir      string
	JSONSummary bool
	SendEmail   bool
}

// Socket is root's way in: nmbd's own client bodies. Each returns an exit code and has
// written its own output.
type Socket struct {
	Status  func(asJSON bool, stdout, stderr io.Writer) int
	Results func(outages bool, stdout, stderr io.Writer) int
	Speed   func(cancel bool, stdout, stderr io.Writer) int
	Config  func(op ConfigOp, arg string, stdout, stderr io.Writer) int
	// Update is nmbd --update-check (apply false) or --update-apply --yes (apply true).
	Update func(apply bool, stdout, stderr io.Writer) int
	// Terms is nmb-cli terms: list, show, accept or withdraw one engine's terms (root).
	Terms func(op, engine string, stdin io.Reader, stdout, stderr io.Writer) int
	// LLM is a fresh summary for AI made by nmbd (verb diag.llm, as the bot's /llm): the text.
	LLM func() ([]byte, error)
	// Report runs offline or live dossier exports (--window, --html, --csv-dir, --json-summary, --send-email).
	Report func(opts ReportOptions, stdout, stderr io.Writer) int
}

// Deps are everything the program takes from outside.
type Deps struct {
	Root          bool // the real uid is 0
	Stdin         io.Reader
	StdinTerminal bool
	Stdout        io.Writer
	Stderr        io.Writer
	Socket        Socket
	Web           Web
	Version       string
	// ReadSecret reads one line from the terminal without echo (the menu's web password);
	// nil: the menu asks for none and its web reads are refused.
	ReadSecret func(prompt string) (string, error)
}

// route says how a command is served.
type route int

const (
	routeLocal route = iota // in the program itself
	routeRoot               // root: nmbd's clients; others: the web API (reads only)
	routeWeb                // always the web API
)

// command is one row of the table.
type command struct {
	name   string
	minArg int
	maxArg int
	write  bool
	route  route
	flags  string // the options it takes besides --json and --web, e.g. "yes apply"
	help   string // its line of the usage text
}

// call is one parsed command.
type call struct {
	cmd   command
	name  string   // the command's words, e.g. "speed results"
	args  []string // its arguments
	arg   string   // its first argument ("" none)
	json  bool
	web   bool // --web: the web API even for root
	write bool // the command changes something (root only)
	opt   options
}

// Main runs one command and returns the exit code.
func Main(d Deps, args []string) int {
	c, err := parse(args)
	if err != nil {
		_, _ = fmt.Fprintf(d.Stderr, "nmb-cli: %v\n%s", err, usage())
		return ExitUsage
	}
	return dispatch(d, c)
}

// dispatch runs a parsed command on its route.
func dispatch(d Deps, c call) int {
	switch {
	case c.cmd.route == routeLocal:
		return local(d, c)
	case c.name == "report" && c.hasReportFlags():
		return dispatchReport(d, c)
	case d.Root && !c.web && c.cmd.route == routeRoot && !needsWebForJSON(c):
		return viaSocket(d, c)
	case d.Root && !c.web && c.name == "llm":
		return llmViaSocket(d, c)
	case c.write:
		_, _ = fmt.Fprintf(d.Stderr, "nmb-cli: %s: refused: root only (run it with sudo)\n", c.name)
		return ExitFailure
	}
	return viaWeb(d, c)
}

func dispatchReport(d Deps, c call) int {
	if c.web {
		_, _ = fmt.Fprintln(d.Stderr, "nmb-cli: report: refused: export flags cannot use --web")
		return ExitUsage
	}
	if !d.Root {
		_, _ = fmt.Fprintln(d.Stderr, "nmb-cli: report: refused: root only (run it with sudo)")
		return ExitFailure
	}
	if d.Socket.Report == nil {
		_, _ = fmt.Fprintln(d.Stderr, "nmb-cli: report: refused: unavailable")
		return ExitFailure
	}
	return d.Socket.Report(c.reportOptions(), d.Stdout, d.Stderr)
}

// needsWebForJSON: the settings area prints text; their JSON comes from the web API.
func needsWebForJSON(c call) bool {
	return c.json && (c.name == "config list" || c.name == "config get")
}

// viaSocket runs a command with nmbd's own clients (root).
func viaSocket(d Deps, c call) int {
	s, o, e := d.Socket, d.Stdout, d.Stderr
	switch c.name {
	case "status":
		return s.Status(c.json, o, e)
	case "speed run", "speed cancel":
		return s.Speed(c.name == "speed cancel", o, e)
	case "speed results", "outages":
		return s.Results(c.name == "outages", o, e)
	case "config list":
		return s.Config(ConfigList, c.arg, o, e)
	case "config get":
		return s.Config(ConfigGet, c.arg, o, e)
	case "config set":
		return s.Config(ConfigSet, c.arg, o, e)
	case "update":
		return s.Update(c.opt.apply, o, e)
	case "terms list", "terms show", "terms withdraw":
		return s.Terms(strings.TrimPrefix(c.name, "terms "), c.arg, d.Stdin, o, e)
	case "terms accept":
		if !d.StdinTerminal { // the owner types yes; a pipe or a script cannot accept terms
			_, _ = fmt.Fprintln(e, "nmb-cli: terms accept: refused: needs a terminal (the owner types yes)")
			return ExitFailure
		}
		return s.Terms("accept", c.arg, d.Stdin, o, e)
	default: // run: parse checked the action
		return runAction(d, c)
	}
}
