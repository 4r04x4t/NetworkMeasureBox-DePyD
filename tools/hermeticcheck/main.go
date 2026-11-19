// Command hermeticcheck refuses code that would make a test depend on the machine, and product
// code that reaches past its interfaces (brief F-06 5.8; REQ-CL-0234): real-clock calls, process
// starts, the environment, machine paths, network addresses that are not reserved, silent skips,
// test packages without host.Main, netns tests with statements outside their bed, and package
// initialisation that does more than build values. Test files are checked as strictly as
// product files; the allowed places (-allowed) each name the rules they relax and why.
//
// It reads source only, with go/parser and go/ast of the standard library: it needs no types,
// so it is strict where a type would decide (a method named Dial is checked on any receiver).
//
// Usage: hermeticcheck [-allowed] [-list-tier netns|guest] [module folder]
// Exit status: 0 nothing found, 1 findings, 2 usage or parse error.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("hermeticcheck", flag.ContinueOnError)
	fs.SetOutput(stderr)
	allowed := fs.Bool("allowed", false, "print the allowed places and exit")
	tierName := fs.String("list-tier", "", "print the tests that declare this tier (netns or guest), per package")
	modOverride := fs.String("module", "", "module path (default: read from go.mod)")
	if err := fs.Parse(args); err != nil || fs.NArg() > 1 {
		return 2
	}
	if err := errors.Join(validatePlaces(Allowed()), validateNames(AllowedNames()), validateFiles(AllowedFiles())); err != nil {
		fmt.Fprintln(stderr, "hermeticcheck:", err)
		return 2
	}
	if *allowed {
		fmt.Fprint(stdout, printAllowed(Allowed(), AllowedNames())+printFiles(AllowedFiles()))
		return 0
	}
	m, err := open(fs.Arg(0), *modOverride)
	if err != nil {
		fmt.Fprintln(stderr, "hermeticcheck:", err)
		return 2
	}
	if *tierName != "" {
		return printTier(m, *tierName, stdout, stderr)
	}
	findings := check(m)
	for _, f := range findings {
		fmt.Fprintf(stdout, "%s:%d: %s: %s\n", f.File, f.Line, f.Rule, f.Msg)
	}
	if len(findings) > 0 {
		fmt.Fprintf(stderr, "hermeticcheck: %d findings\n", len(findings))
		return 1
	}
	fmt.Fprintf(stdout, "hermeticcheck: %d packages, no findings\n", len(m.order))
	return 0
}

func open(dir, modOverride string) (*module, error) {
	if dir == "" {
		dir = "."
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	root, modPath := abs, modOverride
	if modOverride == "" {
		if root, modPath, err = findRoot(abs); err != nil {
			return nil, err
		}
	}
	return load(root, modPath)
}

func printTier(m *module, tierName string, stdout, stderr io.Writer) int {
	if tierName != "netns" && tierName != "guest" {
		fmt.Fprintln(stderr, "hermeticcheck: -list-tier takes netns or guest")
		return 2
	}
	for _, ip := range m.order {
		if tests := listTier(m.pkgs[ip], tierName); len(tests) > 0 {
			fmt.Fprintf(stdout, "%s\t^(%s)$\n", ip, strings.Join(tests, "|"))
		}
	}
	return 0
}

// check runs every rule over the module and returns the findings sorted by file and line.
func check(m *module) []Finding {
	var out []Finding
	for _, ip := range m.order {
		pk := m.pkgs[ip]
		rep := func(f *file) reporter {
			return reporter{m: m, f: f, relaxed: append(relaxedFor(pk.dir, f.test), relaxedForFile(f.name)...), out: &out}
		}
		for _, f := range pk.files {
			checkFile(rep(f))
			if f.test {
				checkTestFuncs(rep(f))
			}
		}
		checkTestMain(m, pk, func(f *file) []string { return append(relaxedFor(pk.dir, f.test), relaxedForFile(f.name)...) }, &out)
		checkInit(m, pk, func(f *file) reporter {
			owner := m.pkgs[ownerPath(m, f)]
			return reporter{m: m, f: f, relaxed: append(relaxedFor(owner.dir, f.test), relaxedForFile(f.name)...), out: &out}
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].File != out[j].File {
			return out[i].File < out[j].File
		}
		return out[i].Line < out[j].Line
	})
	return dedupe(out)
}

// ownerPath is the import path of the package folder a file is in.
func ownerPath(m *module, f *file) string {
	dir := filepath.ToSlash(filepath.Dir(f.name))
	if dir == "." {
		return m.path
	}
	return m.path + "/" + dir
}

// dedupe drops a finding that a followed call reported twice.
func dedupe(in []Finding) []Finding {
	var out []Finding
	seen := map[Finding]bool{}
	for _, f := range in {
		if !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	return out
}
