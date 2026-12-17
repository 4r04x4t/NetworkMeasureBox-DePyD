//go:build !router

package nmbcli

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Bounds of the arguments.
const (
	defaultLines = 200   // logs -n, as Python's
	maxLines     = 10000 // logs -n
	maxGrep      = 128   // logs --grep, bytes
	maxName      = 32    // a service, engine or screen name
)

// options are the command options besides --json and --web.
type options struct {
	yes, apply             bool
	lines                  int
	level, grep            string
	window, lang           string
	htmlPath, csvDir       string
	jsonSummary, sendEmail bool
}

func (c call) hasReportFlags() bool {
	o := c.opt
	return o.window != "" || o.lang != "" || o.htmlPath != "" || o.csvDir != "" || o.jsonSummary || o.sendEmail
}

func (c call) reportOptions() ReportOptions {
	o := c.opt
	return ReportOptions{
		Window: o.window, Lang: o.lang, HTMLPath: o.htmlPath, CSVDir: o.csvDir,
		JSONSummary: o.jsonSummary || c.json, SendEmail: o.sendEmail,
	}
}

// commands is the whole surface; the usage text lists the same rows.
func commands() []command {
	return []command{
		{name: "status", route: routeRoot, help: "status               the daemon's status"},
		{name: "speed run", write: true, route: routeRoot, help: "speed run            ask the daemon for a speed test and wait for it (root)"},
		{name: "speed cancel", write: true, route: routeRoot, help: "speed cancel         stop the running and waiting speed tests (root)"},
		{name: "speed results", route: routeRoot, help: "speed results        the stored speed test rows"},
		{name: "latest", maxArg: 1, route: routeWeb, help: "latest [ENGINE]      the newest result of every engine, or of one"},
		{name: "outages", route: routeRoot, help: "outages              the stored outage rows"},
		{name: "config list", maxArg: 1, route: routeRoot, help: "config list [SECT]   the settings, or one section of them"},
		{name: "config get", minArg: 1, maxArg: 1, route: routeRoot, help: "config get KEY       one setting"},
		{name: "config set", minArg: 1, maxArg: 1, write: true, route: routeRoot, help: "config set KEY=VAL   change one setting (root)"},
		{name: "report", route: routeWeb, flags: "window lang html csv-dir json-summary send-email",
			help: "report [OPTS]        SLA dossier (--window, --html, --csv-dir, --send-email)"},
		{name: "llm", maxArg: 1, route: routeWeb, help: "llm [fresh]          AI summary (Markdown); fresh runs MTR, PMTU, STUN, DNS"},
		{name: "logs", maxArg: 1, route: routeWeb, flags: "lines level grep",
			help: "logs [SERVICE]       log lines, newest last (-n N, --level L, --grep TEXT)"},
		{name: "show", minArg: 1, maxArg: 1, route: routeWeb, help: "show SCREEN          the data of one screen as JSON"},
		{name: "api", minArg: 1, maxArg: 1, route: routeWeb, help: "api PATH             GET one allow-listed /api path as JSON"},
		{name: "run", minArg: 1, maxArg: 2, write: true, route: routeRoot, flags: "yes",
			help: "run ACTION [K=V]     run one action (root; --yes where asked)"},
		{name: "update", route: routeRoot, flags: "apply yes", help: "update [--apply --yes] check for a release, or install it (root)"},
		{name: "terms list", write: true, route: routeRoot, help: "terms list           each engine's terms state and link (root)"},
		{name: "terms show", minArg: 1, maxArg: 1, write: true, route: routeRoot, help: "terms show ENGINE    the terms of ookla, rtr or ooni (root)"},
		{name: "terms accept", minArg: 1, maxArg: 1, write: true, route: routeRoot, help: "terms accept ENGINE  show the terms, accept by typing yes (root, terminal)"},
		{name: "terms withdraw", minArg: 1, maxArg: 1, write: true, route: routeRoot, help: "terms withdraw ENGINE withdraw the acceptance (root)"},
		{name: "donate", route: routeLocal, help: "donate               the project's donation addresses"},
		{name: "menu", route: routeLocal, help: "menu                 a numbered menu of these commands (terminal)"},
		{name: "version", route: routeLocal, help: "version              the program's version"},
		{name: "help", route: routeLocal, help: "help                 this text"},
	}
}

// parse reads [--web] [--json] <command words> [arguments] [options]; options may stand anywhere.
func parse(args []string) (call, error) {
	var c call
	var words []string
	var used []string
	helpAsked := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") || a == "-" {
			words = append(words, a)
			continue
		}
		name, n, err := c.option(args[i:])
		if err != nil {
			return c, err
		}
		helpAsked = helpAsked || name == "help"
		used = append(used, name)
		i += n
	}
	if helpAsked {
		words = []string{"help"}
	}
	c, err := match(c, words)
	if err != nil {
		return c, err
	}
	return finish(c, used)
}

// option reads one option at args[0]; it returns its name and how many more words it took.
func (c *call) option(args []string) (string, int, error) {
	a, val := args[0], ""
	if k, v, ok := strings.Cut(a, "="); ok && strings.HasPrefix(a, "--") {
		a, val = k, v
	}
	switch a {
	case "--json":
		c.json = true
		return "json", 0, nil
	case "--web":
		c.web = true
		return "web", 0, nil
	case "-h", "--help":
		return "help", 0, nil
	case "--yes":
		c.opt.yes = true
		return "yes", 0, nil
	case "--apply":
		c.opt.apply = true
		return "apply", 0, nil
	case "--json-summary":
		c.opt.jsonSummary = true
		return "json-summary", 0, nil
	case "--send-email":
		c.opt.sendEmail = true
		return "send-email", 0, nil
	case "-n", "--lines", "--level", "--grep", "--window", "--lang", "--html", "--csv-dir":
		return c.valueOption(a, val, args)
	}
	return "", 0, fmt.Errorf("unknown option %q", args[0])
}

// valueOption reads an option with a value (--x=v or --x v).
func (c *call) valueOption(name, val string, args []string) (string, int, error) {
	took := 0
	if !strings.Contains(args[0], "=") {
		if len(args) < 2 {
			return "", 0, fmt.Errorf("%s needs a value", name)
		}
		val, took = args[1], 1
	}
	var err error
	switch name {
	case "-n", "--lines":
		c.opt.lines, err = linesValue(val)
		return "lines", took, err
	case "--level":
		c.opt.level, err = levelValue(val)
		return "level", took, err
	case "--window", "--lang", "--html", "--csv-dir":
		return c.reportValueOption(name, val, took)
	}
	c.opt.grep, err = grepValue(val)
	return "grep", took, err
}

func (c *call) reportValueOption(name, val string, took int) (string, int, error) {
	if val == "" || len(val) > 512 || strings.ContainsFunc(val, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		return "", 0, fmt.Errorf("%s takes a non-empty value without control characters", name)
	}
	switch name {
	case "--window":
		c.opt.window = val
		return "window", took, nil
	case "--lang":
		c.opt.lang = val
		return "lang", took, nil
	case "--html":
		c.opt.htmlPath = val
		return "html", took, nil
	}
	c.opt.csvDir = val
	return "csv-dir", took, nil
}

func linesValue(v string) (int, error) {
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > maxLines {
		return 0, fmt.Errorf("-n takes a number from 1 to %d", maxLines)
	}
	return n, nil
}

// errLevel names the levels of the web's log reader (/api/dev/logs).
var errLevel = errors.New("--level takes all, trace, debug, info, warn or error")

func levelValue(v string) (string, error) {
	v = strings.ToLower(v)
	if v == "warning" {
		v = "warn"
	}
	if !slices.Contains([]string{"all", "trace", "debug", "info", "warn", "error"}, v) {
		return "", errLevel
	}
	return v, nil
}

func grepValue(v string) (string, error) {
	if v == "" || len(v) > maxGrep || strings.ContainsFunc(v, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		return "", fmt.Errorf("--grep takes 1 to %d bytes of plain text", maxGrep)
	}
	return v, nil
}

// match finds the longest command name the words start with and checks its argument count.
func match(c call, words []string) (call, error) {
	if len(words) == 0 {
		return c, errors.New("no command")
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
		c.cmd, c.name, c.write, c.args = cmd, cmd.name, cmd.write, rest
		if len(rest) > 0 {
			c.arg = rest[0]
		}
		return c, nil
	}
	return c, fmt.Errorf("unknown command %q", strings.Join(words, " "))
}

// finish checks the options against the command and its arguments against their sets.
func finish(c call, used []string) (call, error) {
	for _, u := range used {
		if u == "json" || u == "web" || u == "help" || slices.Contains(strings.Fields(c.cmd.flags), u) {
			continue
		}
		return c, fmt.Errorf("%s: the option %s is not taken", c.name, optionName(u))
	}
	if c.json && c.write {
		return c, fmt.Errorf("%s: --json is not taken (a change, not a read)", c.name)
	}
	if c.opt.lines == 0 {
		c.opt.lines = defaultLines
	}
	if c.name == "update" {
		return checkUpdate(c)
	}
	return c, checkArgs(c)
}

func optionName(u string) string {
	if u == "lines" {
		return "-n"
	}
	return "--" + u
}

// checkUpdate: --apply is a change and needs --yes (as Python's); --yes alone is refused.
func checkUpdate(c call) (call, error) {
	switch {
	case c.opt.apply && !c.opt.yes:
		return c, errors.New("update: --apply needs --yes")
	case c.opt.yes && !c.opt.apply:
		return c, errors.New("update: --yes goes with --apply")
	case c.opt.apply && c.json:
		return c, errors.New("update: --json is not taken with --apply")
	}
	c.write = c.opt.apply
	return c, nil
}

// checkArgs checks the arguments that come from a fixed set.
func checkArgs(c call) error {
	if c.arg != "" {
		if err := checkOptional(c); err != nil {
			return err
		}
	}
	switch c.name {
	case "logs":
		if c.arg != "" && !plainName(c.arg) {
			return errors.New("logs: a service name is lower-case letters, digits, '-' and '_'")
		}
	case "show":
		if _, ok := screenPaths(c.arg); !ok {
			return fmt.Errorf("show: unknown screen %q (one of: %s)", c.arg, strings.Join(screenNames(), ", "))
		}
	case "api":
		if !apiAllowed(c.arg) {
			return fmt.Errorf("api: %q is not an allowed read (see docs/cli/nmb-cli.md)", c.arg)
		}
	case "run":
		return checkRun(c)
	case "terms show", "terms accept", "terms withdraw":
		if !slices.Contains(termsEngines(), c.arg) {
			return fmt.Errorf("%s: unknown engine %q (one of: %s)", c.name, c.arg, strings.Join(termsEngines(), ", "))
		}
	}
	return nil
}

// checkOptional checks the optional arguments of latest and llm.
func checkOptional(c call) error {
	switch {
	case c.name == "latest" && !slices.Contains(engines(), c.arg):
		return fmt.Errorf("latest: unknown engine %q (one of: %s)", c.arg, strings.Join(engines(), ", "))
	case c.name == "llm" && c.arg != "fresh":
		return errors.New("llm: the only argument is \"fresh\"")
	}
	return nil
}

// plainName is 1..maxName of a-z, 0-9, '-' and '_'.
func plainName(s string) bool {
	return s != "" && len(s) <= maxName && strings.Trim(s, "abcdefghijklmnopqrstuvwxyz0123456789-_") == ""
}

// termsEngines are the engines with terms (fulld.TermsEngines; nmbcli does not import fulld).
func termsEngines() []string { return []string{"ookla", "rtr", "ooni"} }
