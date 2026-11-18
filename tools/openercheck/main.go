// Command openercheck is T-30 of F-04a 6.3 (brief C-01 6.3 and 9, O-F04-005, O-F04-198,
// O-F04-199, O-F04-645): no Go package outside the allow-list spec/files/openers.json names
// nmb.conf, its lock, its temporary files or a path table entry of the file (the native entries
// and the Python entries of the migrating box). Only the configuration store writes the file;
// each read-only opener is a row with its entry, owner and reason; a package not built yet holds
// its place as pending:<package> (which allows nothing); P-03 never opens the file.
//
// It reads source only and type-checks the module with go/types (standard library; the standard
// library itself is an empty stand-in), so it sees every text the compiler knows: a literal, a
// constant of any package of the module (an exported constant of the store used elsewhere too),
// a concatenation of constants, a package variable whose initial value is such a text, a slice
// of constant characters, the parts of a name in one file (the constants "nmb" and "conf" handed
// to fmt.Sprintf or strings.Join) and a file embedded with go:embed. A file of a read-only
// opener that names the file holds no write function, write flag or write method.
//
// Not seen: a name the program builds at run time from texts that are not constants of one
// file (read from a file, made character by character, returned by a function of another
// package). The check is a gate on what the code says; T-31's file-access recorder is the
// run-time side and review the guard against a name hidden on purpose.
//
// Usage: openercheck [-allow spec/files/openers.json] [module folder]
// Exit status: 0 nothing found, 1 findings, 2 usage, read or parse error.
package main

import (
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("openercheck", flag.ContinueOnError)
	flags.SetOutput(stderr)
	allow := flags.String("allow", filepath.Join("spec", "files", "openers.json"), "the allow-list, relative to the module folder")
	if err := flags.Parse(args); err != nil || flags.NArg() > 1 {
		return 2
	}
	root := "."
	if flags.NArg() == 1 {
		root = flags.Arg(0)
	}
	findings, err := check(root, *allow)
	if err != nil {
		fmt.Fprintln(stderr, "openercheck:", err)
		return 2
	}
	for _, f := range findings {
		fmt.Fprintf(stdout, "%s:%d: package %s %s\n", f.File, f.Line, f.Package, f.Why)
	}
	if len(findings) > 0 {
		fmt.Fprintf(stderr, "openercheck: %d findings\n", len(findings))
		return 1
	}
	fmt.Fprintln(stdout, "openercheck: no opener outside the allow-list")
	return 0
}

// check reads the module path and the allow-list and scans the module.
func check(root, allow string) ([]Finding, error) {
	gomod, err := fs.ReadFile(osFS(root), "go.mod")
	if err != nil {
		return nil, fmt.Errorf("reading go.mod: %w", err)
	}
	mod := modulePath(string(gomod))
	if mod == "" {
		return nil, fmt.Errorf("go.mod has no module line")
	}
	data, err := fs.ReadFile(osFS(root), filepath.ToSlash(allow))
	if err != nil {
		return nil, fmt.Errorf("reading the allow-list: %w", err)
	}
	a, err := ParseAllowList(data)
	if err != nil {
		return nil, err
	}
	return Scan(root, mod, a)
}

// osFS is the folder as an fs.FS: names stay below it (fs.ValidPath refuses "..").
func osFS(dir string) fs.FS { return os.DirFS(dir) }

func modulePath(gomod string) string {
	for _, line := range strings.Split(gomod, "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[0] == "module" {
			return f[1]
		}
	}
	return ""
}
