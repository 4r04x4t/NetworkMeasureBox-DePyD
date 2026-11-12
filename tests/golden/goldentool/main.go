// Command goldentool is the JSON side of tools/pyref.sh and tools/differential.sh (brief F-05
// 5.3, 5.5): it merges a capture into a case file, turns capture runs into protocol lines,
// checks adapter output, compares sides and writes the differential report, searches the
// reference's sources, and prints review hashes. Every JSON it writes goes through goldenfile, so
// the scripts and the gate share one canonical form.
//
// Exit status: 0 done; 1 findings (compare); 2 usage or harness error; 3 the four runs of a case
// differ (recorded as runs_differ); 4 a capture run was not hermetic; 5 a source-search hit that
// groups.tsv does not allow.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"nmb/tests/golden/goldenfile"
)

// Exit codes of the tool.
const (
	exitOK         = 0
	exitFindings   = 1
	exitUsage      = 2
	exitRunsDiffer = 3
	exitNotSealed  = 4
	exitSearchHit  = 5
)

// errExit carries an exit code other than 2 through the commands.
type errExit struct {
	code int
	msg  string
}

func (e errExit) Error() string { return e.msg }

type command struct {
	name  string
	usage string
	run   func(args []string, out io.Writer) error
}

func commands() []command {
	return []command{
		{"validate", "validate CASE...: load each case with the repository's suite", cmdValidate},
		{"case-input", "case-input CASE OUT: write the case's input object", cmdCaseInput},
		{"stage", "stage INPUT GOLDEN RUNDIR GROUP: fill a run folder of a batch", cmdStage},
		{"case-runs", "case-runs INPUT: the four runs (zone, seed) of an input", cmdCaseRuns},
		{"new-case", "new-case GROUP NAME INPUT OUT: an open case for an input", cmdNewCase},
		{"plant-review", "plant-review CASE: the self-test's planted review", cmdPlantReview},
		{"merge", "merge CASE PROVENANCE RUN1 RUN2 RUN3 RUN4: write python and provenance", cmdMerge},
		{"python-line", "python-line GROUP INPUTFILE RUN1 RUN2 RUN3 RUN4: one protocol line of side python", cmdPythonLine},
		{"search", "search GROUP EXPORT MODULES OUT: source search of 5.3 point 6", cmdSearch},
		{"kinds", "kinds GROUP SIDE: the --kinds line of side python or mixed:<id> from groups.tsv", cmdKinds},
		{"kinds-within", "kinds-within GROUP SIDE KINDSLINE: a mixed side declares only bridge surfaces", cmdKindsWithin},
		{"filter", "filter KINDSLINE IN OUT: copy the inputs a side accepts", cmdFilter},
		{"export-cases", "export-cases GROUP OUT: each case's input as <name>.json", cmdExportCases},
		{"corpus", "corpus GROUP CALL KIND CORPUSDIR OUT: Go fuzz corpus files as inputs", cmdCorpus},
		{"lines", "lines SIDE IN FILE: check an adapter's output against its inputs", cmdLines},
		{"compare", "compare GROUP ALLIN REPORTDIR SIDE=IN:FILE...: compare the sides and write the report", cmdCompare},
		{"field", "field JSONFILE PATH: print the value at a dotted path (canonical)", cmdField},
		{"hash-kf", "hash-kf ID...: the review hash of register entries", cmdHashKF},
		{"hash-python", "hash-python CASE: the hash of the case's python field (an exchange: its recording)", cmdHashPython},
		{"harness-hash", "harness-hash: the hash of the harness files", cmdHarnessHash},
		{"harness-files", "harness-files: the harness files and folders, one per line", cmdHarnessFiles},
	}
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, out, errOut io.Writer) int {
	if len(args) == 0 {
		usage(errOut)
		return exitUsage
	}
	for _, c := range commands() {
		if c.name != args[0] {
			continue
		}
		err := c.run(args[1:], out)
		if err == nil {
			return exitOK
		}
		fmt.Fprintf(errOut, "goldentool %s: %v\n", c.name, err)
		var e errExit
		if errors.As(err, &e) {
			return e.code
		}
		return exitUsage
	}
	usage(errOut)
	return exitUsage
}

func usage(w io.Writer) {
	fmt.Fprintln(w, "usage: goldentool COMMAND ARGS")
	for _, c := range commands() {
		fmt.Fprintln(w, "  "+c.usage)
	}
}

func needArgs(args []string, n int) error {
	if len(args) != n {
		return fmt.Errorf("want %d arguments, got %d", n, len(args))
	}
	return nil
}

func suite() (*goldenfile.Suite, error) {
	cfg, err := goldenfile.DefaultConfig()
	if err != nil {
		return nil, err
	}
	if g := os.Getenv("NMB_GOLDEN_DIR"); g != "" {
		cfg.Golden = g
	}
	return goldenfile.NewSuite(cfg)
}
