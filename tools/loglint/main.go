// Command loglint is the log's analysis pass of the gate (brief C-03 3.11.6; part of T-C03-15
// and T-C03-67) over the module's product code: every Logger call has a constant event code of
// the grammar; no field name on C-04's name list; no values key that the logger alone writes; no
// whole value formatted into msg; no log or log/slog default logger outside internal/obs/log; no
// implementation of the Scrubber interface outside C-04 and the test bed, so no release can ship
// a pass-through.
//
// It reads source only, with go/parser and go/ast: it has no types, so a Logger call is any
// method call of a Logger method's name with two or more arguments in a file that imports
// internal/obs/log; another type's method of that name carries "//loglint:ignore <reason>" on its
// line. Test files are not product code and are not checked.
//
// Usage: loglint [-module path] [-names file] [module folder]
// Exit status: 0 nothing found, 1 findings, 2 usage or read error.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("loglint", flag.ContinueOnError)
	fs.SetOutput(stderr)
	modPath := fs.String("module", "", "module path (default: read from go.mod)")
	namesFile := fs.String("names", "", "C-04's name list: a JSON array of field names (spec/redact/names.json)")
	if err := fs.Parse(args); err != nil || fs.NArg() > 1 {
		return 2
	}
	m, err := open(fs.Arg(0), *modPath)
	if err != nil {
		fmt.Fprintln(stderr, "loglint:", err)
		return 2
	}
	c := &checker{m: m}
	if *namesFile != "" {
		raw, err := os.ReadFile(*namesFile) // #nosec G304 -- the name list the gate names
		if err != nil || json.Unmarshal(raw, &c.names) != nil {
			fmt.Fprintln(stderr, "loglint: cannot read the name list")
			return 2
		}
	} else {
		fmt.Fprintln(stderr, "loglint: no name list given (C-04's spec/redact/names.json does not exist yet): rule name not run")
	}
	for _, f := range m.files {
		if !f.test {
			c.file(f)
		}
	}
	c.scrubberImpls()
	sort.Slice(c.out, func(i, j int) bool {
		if c.out[i].File != c.out[j].File {
			return c.out[i].File < c.out[j].File
		}
		return c.out[i].Line < c.out[j].Line
	})
	for _, f := range c.out {
		fmt.Fprintf(stdout, "%s:%d: %s: %s\n", f.File, f.Line, f.Rule, f.Msg)
	}
	if len(c.out) > 0 {
		fmt.Fprintf(stderr, "loglint: %d findings\n", len(c.out))
		return 1
	}
	return 0
}
