//go:build !router

package nmbcli

import (
	"bufio"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// The menu: a numbered text menu over the same commands (the owner excluded the full-screen
// TUI). Each choice runs the command through Main, so the menu has no logic of its own. It
// runs only when standard input is a terminal; "menu --json" lists the entries for scripts.

const (
	menuPrompt  = "Choose a number (0 quits): "
	menuPWAsk   = "Web password (not shown): "
	maxMenuLine = 64
)

// menuItem is one entry: the command line it runs, and whether only root may choose it.
type menuItem struct {
	args []string
	root bool
}

func menuItems() []menuItem {
	return []menuItem{
		{args: []string{"status"}},
		{args: []string{"latest"}},
		{args: []string{"speed", "results"}},
		{args: []string{"outages"}},
		{args: []string{"logs", "-n", "50"}},
		{args: []string{"config", "list"}},
		{args: []string{"update"}},
		{args: []string{"speed", "run"}, root: true},
		{args: []string{"speed", "cancel"}, root: true},
		{args: []string{"donate"}},
		{args: []string{"version"}},
	}
}

// menuFor are the entries this user may choose.
func menuFor(root bool) []menuItem {
	var out []menuItem
	for _, it := range menuItems() {
		if root || !it.root {
			out = append(out, it)
		}
	}
	return out
}

func menu(d Deps, c call) int {
	items := menuFor(d.Root)
	if c.json {
		type entry struct {
			Number  int    `json:"number"`
			Command string `json:"command"`
		}
		out := []entry{}
		for i, it := range items {
			out = append(out, entry{i + 1, strings.Join(it.args, " ")})
		}
		return writeJSON(d, out)
	}
	if !d.StdinTerminal || d.Stdin == nil {
		_, _ = fmt.Fprintln(d.Stderr, "nmb-cli: menu: refused: standard input is not a terminal (menu --json lists the entries)")
		return ExitUsage
	}
	return menuLoop(d, items)
}

// menuLoop shows the entries and runs the chosen one until 0, q or the end of the input.
func menuLoop(d Deps, items []menuItem) int {
	in := bufio.NewReader(d.Stdin)
	var pw string
	for {
		for i, it := range items {
			_, _ = fmt.Fprintf(d.Stdout, "%2d  %s\n", i+1, strings.Join(it.args, " "))
		}
		_, _ = fmt.Fprint(d.Stdout, menuPrompt)
		line, err := in.ReadString('\n')
		choice := strings.TrimSpace(line)
		if err != nil && choice == "" || choice == "0" || choice == "q" {
			_, _ = fmt.Fprintln(d.Stdout)
			return ExitOK
		}
		n, convErr := strconv.Atoi(choice)
		if convErr != nil || n < 1 || n > len(items) || len(line) > maxMenuLine {
			_, _ = fmt.Fprintf(d.Stdout, "No entry %q.\n\n", oneLine(choice))
			continue
		}
		pw = runMenuItem(d, items[n-1].args, pw)
		_, _ = fmt.Fprintln(d.Stdout)
	}
}

// runMenuItem runs one entry; a web read asks the web password once and keeps it for the
// session in memory only. It returns the password to keep ("" none).
func runMenuItem(d Deps, args []string, pw string) string {
	c, err := parse(args)
	if err != nil { // the table is fixed; TestMenuEntriesParse keeps it so
		return pw
	}
	if !usesWeb(d, c) {
		sub := d
		sub.Stdin, sub.StdinTerminal = nil, false
		dispatch(sub, c)
		return pw
	}
	if pw == "" {
		pw, err = askPassword(d)
		if err != nil {
			_, _ = fmt.Fprintf(d.Stderr, "nmb-cli: %s: refused: %v\n", c.name, err)
			return ""
		}
	}
	sub := d
	sub.Stdin, sub.StdinTerminal = strings.NewReader(pw+"\n"), false
	if dispatch(sub, c) != ExitOK {
		return "" // a refused login is asked again next time
	}
	return pw
}

// usesWeb: the command reads through the web API for this user.
func usesWeb(d Deps, c call) bool {
	return c.cmd.route == routeWeb || c.cmd.route == routeRoot && !d.Root
}

func askPassword(d Deps) (string, error) {
	if d.ReadSecret == nil {
		return "", errors.New("the password cannot be asked without echo here")
	}
	pw, err := d.ReadSecret(menuPWAsk)
	if err != nil || pw == "" || len(pw) > maxPassword || strings.ContainsAny(pw, "\r\n") {
		return "", errors.New("no usable password")
	}
	return pw, nil
}
