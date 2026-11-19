// Command speccheck checks the specification of a repository (F-04.md 1.5, brief F-07 4.6): every
// spec file against its meta-schema in the restricted schema subset, the subset's own rules
// (schema_ref_form, named_type_form, top_level_object, the map form, x-any scope), the
// cross-references (x-ref-kind) and cited ids, the kinds registry, the shared roots, local copies
// of code lists and the module registry. Checks that later packages build are listed by name and
// printed as not built, never passed.
//
// Usage: speccheck [-root DIR] [-only CHECK,...] [-skip CHECK,...] [-list]
//
// Every finding is one line "code<TAB>file<TAB>pointer<TAB>message", sorted; a tab, a line
// end, a backslash or a control character in a field (a member name or a file name is
// repository input) is written as an escape (tools/speccheck/report), so a line is always one
// finding. Only files of the repository are read, no link is followed, and nothing is written.
// Exit status: 0 no finding, 1 findings, 2 a usage error or a tree that cannot be read.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"nmb/tools/speccheck/report"
	"nmb/tools/speccheck/schema"
	"nmb/tools/speccheck/specfs"
	"nmb/tools/speccheck/spectree"
)

func main() {
	os.Exit(runMain(os.Args[1:], os.Stdout, os.Stderr))
}

func runMain(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("speccheck", flag.ContinueOnError)
	fs.SetOutput(stderr)
	root := fs.String("root", ".", "the repository root")
	only := fs.String("only", "", "run only these checks (comma-separated)")
	skip := fs.String("skip", "", "leave out these checks (comma-separated)")
	list := fs.Bool("list", false, "print every check and whether it is built, then exit")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return 2
	}
	if *list {
		for _, c := range checkList() {
			state := "built"
			if c.builtBy != "" {
				state = "not built (" + c.builtBy + ")"
			}
			fmt.Fprintf(stdout, "%s\t%s\n", c.name, state)
		}
		return 0
	}
	selected, err := selectChecks(*only, *skip)
	if err != nil {
		fmt.Fprintln(stderr, "speccheck:", err)
		return 2
	}
	return checkTree(*root, selected, stdout, stderr)
}

func checkTree(root string, selected []string, stdout, stderr io.Writer) int {
	repo, err := specfs.Open(root)
	if err != nil {
		fmt.Fprintln(stderr, "speccheck:", report.Field(err.Error()))
		return 2
	}
	defer repo.Close()
	findings, notes, err := Check(repo, selected)
	if err != nil {
		fmt.Fprintln(stderr, "speccheck:", report.Field(err.Error()))
		return 2
	}
	for _, f := range findings {
		fmt.Fprint(stdout, report.Line(f.Code, f.File, f.Pointer, f.Msg))
	}
	for _, n := range notes {
		fmt.Fprintln(stderr, "speccheck: note:", report.Field(n))
	}
	fmt.Fprintf(stderr, "speccheck: %d findings; checks run: %s\n", len(findings), strings.Join(selected, ", "))
	if nb := notBuilt(); nb != "" {
		fmt.Fprintln(stderr, "speccheck: not built yet:", nb)
	}
	if len(findings) > 0 {
		return 1
	}
	return 0
}

// selectChecks turns -only and -skip into the list of built checks to run.
func selectChecks(only, skip string) ([]string, error) {
	var built, names []string
	for _, c := range checkList() {
		names = append(names, c.name)
		if c.builtBy == "" {
			built = append(built, c.name)
		}
	}
	split := func(s string) ([]string, error) {
		var out []string
		for _, n := range strings.Split(s, ",") {
			switch {
			case n == "":
				continue
			case !slices.Contains(names, n):
				return nil, fmt.Errorf("unknown check %q (speccheck -list)", n)
			case !slices.Contains(built, n):
				return nil, fmt.Errorf("check %q is not built yet (speccheck -list); it cannot be run or skipped", n)
			}
			out = append(out, n)
		}
		return out, nil
	}
	o, err := split(only)
	if err != nil {
		return nil, err
	}
	s, err := split(skip)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, c := range built {
		if (len(o) == 0 || slices.Contains(o, c)) && !slices.Contains(s, c) {
			out = append(out, c)
		}
	}
	return out, nil
}

func notBuilt() string {
	var out []string
	for _, c := range checkList() {
		if c.builtBy != "" {
			out = append(out, c.name+" ("+c.builtBy+")")
		}
	}
	return strings.Join(out, ", ")
}

// Check runs the selected checks on one repository and returns the findings and the notes (facts
// a person should know that are no finding, such as a registry file not written yet).
func Check(repo *specfs.Repo, selected []string) ([]schema.Finding, []string, error) {
	t, err := spectree.Load(repo)
	if err != nil {
		return nil, nil, err
	}
	r := newRun(t)
	return r.findings(selected), r.notes, nil
}
