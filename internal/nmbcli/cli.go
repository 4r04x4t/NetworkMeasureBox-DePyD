//go:build !router

// Package nmbcli is nmb-cli, the box's command-line program (package GAPS-LAST, owner
// 2026-12-05: "Fill still missing"). It mirrors the parts of Python's nmb-cli (nmb/tui/cli.py)
// that fit the native build: the status, a speed test and its results, the outages, the
// settings and the report.
//
// Two ways in, no new privilege:
//   - root uses nmbd's own clients: the control socket for the status, the speed test and the
//     rows (the bodies of nmbd --status, --speedtest, --results, --outages), and the settings
//     area of nmbd --config-* (Socket);
//   - any other user reads through the box's web API on 127.0.0.1 with the owner's login, the
//     password on standard input (never an argument or a variable), as Python's CLI read
//     through the API (Web). A change (speed run or cancel, config set) is root's only.
//
// Colour follows nmbd --status (internal/addons/termcolor: NO_COLOR, no terminal, JSON win).
package nmbcli

import (
	"fmt"
	"io"
	"slices"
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

// Socket is root's way in: nmbd's own client bodies. Each returns an exit code and has
// written its own output.
type Socket struct {
	Status  func(asJSON bool, stdout, stderr io.Writer) int
	Results func(outages bool, stdout, stderr io.Writer) int
	Speed   func(cancel bool, stdout, stderr io.Writer) int
	Config  func(op ConfigOp, arg string, stdout, stderr io.Writer) int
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
}

// call is one parsed command.
type call struct {
	name  string // the command's words, e.g. "speed results"
	arg   string // its one argument ("" none)
	json  bool
	web   bool // --web: the web API even for root
	write bool // the command changes something (root only)
}

// command is one row of the table.
type command struct {
	name   string
	minArg int
	maxArg int
	write  bool
	json   bool // takes --json
}

// commands is the whole surface; usage lists the same rows.
func commands() []command {
	return []command{
		{name: "status", json: true},
		{name: "speed run", write: true},
		{name: "speed cancel", write: true},
		{name: "speed results"},
		{name: "outages"},
		{name: "config list", maxArg: 1},
		{name: "config get", minArg: 1, maxArg: 1},
		{name: "config set", minArg: 1, maxArg: 1, write: true},
		{name: "report"},
		{name: "version"},
		{name: "help"},
	}
}

// Main runs one command and returns the exit code.
func Main(d Deps, args []string) int {
	c, err := parse(args)
	if err != nil {
		_, _ = fmt.Fprintf(d.Stderr, "nmb-cli: %v\n%s", err, usage)
		return ExitUsage
	}
	switch c.name {
	case "help":
		_, _ = io.WriteString(d.Stdout, usage)
		return ExitOK
	case "version":
		_, _ = fmt.Fprintf(d.Stdout, "nmb-cli %s\n", d.Version)
		return ExitOK
	}
	if d.Root && !c.web && c.name != "report" {
		return viaSocket(d, c)
	}
	if c.write {
		_, _ = fmt.Fprintf(d.Stderr, "nmb-cli: %s: refused: root only (run it with sudo)\n", c.name)
		return ExitFailure
	}
	return viaWeb(d, c)
}

// parse reads [--web] [--json] <command words> [argument]; flags may stand anywhere.
func parse(args []string) (call, error) {
	var c call
	var words []string
	for _, a := range args {
		switch {
		case a == "--json":
			c.json = true
		case a == "--web":
			c.web = true
		case a == "-h" || a == "--help":
			words = []string{"help"}
		case strings.HasPrefix(a, "-"):
			return c, fmt.Errorf("unknown option %q", a)
		default:
			words = append(words, a)
		}
	}
	return match(c, words)
}

// match finds the longest command name the words start with and checks its arguments.
func match(c call, words []string) (call, error) {
	if len(words) == 0 {
		return c, fmt.Errorf("no command")
	}
	for _, cmd := range slices.Backward(commands()) {
		n := len(strings.Fields(cmd.name))
		if len(words) < n || strings.Join(words[:n], " ") != cmd.name {
			continue
		}
		rest := words[n:]
		if len(rest) < cmd.minArg || len(rest) > cmd.maxArg {
			return c, fmt.Errorf("%s: wrong number of arguments", cmd.name)
		}
		if c.json && !cmd.json {
			return c, fmt.Errorf("%s: --json is not taken (the output is JSON or the daemon's text already)", cmd.name)
		}
		c.name, c.write = cmd.name, cmd.write
		if len(rest) == 1 {
			c.arg = rest[0]
		}
		return c, nil
	}
	return c, fmt.Errorf("unknown command %q", strings.Join(words, " "))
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
	default: // config set: the table has no other row left
		return s.Config(ConfigSet, c.arg, o, e)
	}
}
