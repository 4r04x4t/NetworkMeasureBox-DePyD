package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"nmb/internal/testbed/tier"
)

// maxLine bounds one line of the go test -json stream, as tier.Report does.
const maxLine = 1 << 20

type checkArgs struct {
	mode, list, tsv, json string
	box                   bool          // the run was in box mode: it must have made at least one bed
	allowNotRun           []tier.Reason // the not-run reasons this run accepts; any other is a finding
}

// event is the part of a go test -json record that is printed.
type event struct {
	Action string
	Output string
}

func check(a checkArgs, stdout, stderr io.Writer) int {
	stream, err := os.ReadFile(filepath.Clean(a.json))
	if err != nil {
		fmt.Fprintf(stderr, "tierreport: %v\n", err)
		return exitError
	}
	if err := printStream(stream, stdout); err != nil {
		fmt.Fprintf(stderr, "tierreport: %s: %v\n", a.json, err)
		return exitError
	}
	sum, err := tier.Report(bytes.NewReader(stream), a.mode)
	if err != nil {
		fmt.Fprintf(stderr, "tierreport: %s: %v\n", a.json, err)
		return exitError
	}
	var declared []declaredTest
	if a.list != "" {
		if declared, err = readList(a.list); err != nil {
			fmt.Fprintf(stderr, "tierreport: %s: %v\n", a.list, err)
			return exitError
		}
	}
	if err := writeTSV(a.tsv, sum.Rows); err != nil {
		fmt.Fprintf(stderr, "tierreport: %v\n", err)
		return exitError
	}
	return report(a, sum, declared, stdout)
}

// printStream writes the output records of the stream as go test -v would show them.
func printStream(stream []byte, w io.Writer) error {
	sc := bufio.NewScanner(bytes.NewReader(stream))
	sc.Buffer(make([]byte, 64*1024), maxLine)
	for sc.Scan() {
		var e event
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			return fmt.Errorf("a line is not a go test -json record: %w", err)
		}
		if e.Action == "output" || e.Action == "build-output" {
			if _, err := io.WriteString(w, e.Output); err != nil {
				return err
			}
		}
	}
	return sc.Err()
}

// report prints one line per test and every finding; it returns exitFindings when there is one.
func report(a checkArgs, sum tier.Summary, declared []declaredTest, w io.Writer) int {
	mode := a.mode
	fmt.Fprintf(w, "\nrun %s: %d tests in the stream\n", mode, len(sum.Rows))
	seen := map[string]bool{}
	passed := 0
	var failed []string
	for _, r := range sum.Rows {
		switch r.Result {
		case "pass":
			passed++
		case "fail":
			failed = append(failed, r.Package+" "+r.Test)
		}
		seen[r.Package+" "+r.Test] = true
		reason := ""
		if r.Reason != "" {
			reason = " (" + string(r.Reason) + ")"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s%s\n", r.Tier, r.Package, r.Test, r.Result, reason)
	}
	if len(failed) > 0 {
		fmt.Fprintf(w, "failed in run %s: %s\n", mode, strings.Join(failed, ", "))
	}
	findings := notRunFindings(a, sum.Rows, w)
	for _, v := range sum.Violations {
		fmt.Fprintf(w, "FINDING: %s (brief F-06 5.4.1 (c))\n", v)
		findings++
	}
	for _, d := range declared {
		if !seen[d.pkg+" "+d.test] {
			fmt.Fprintf(w, "FINDING: %s %s declares the %s tier but has no result in the stream\n", d.pkg, d.test, mode)
			findings++
		}
	}
	if a.box {
		fmt.Fprintf(w, "box mode: %d tests passed in beds of their own\n", passed)
		if passed == 0 {
			fmt.Fprintf(w, "FINDING: box mode made no bed: no test of run %s passed (brief F-06 5.4.7: the tier's own tests prove box mode)\n", mode)
			findings++
		}
	}
	if findings > 0 {
		fmt.Fprintf(w, "tierreport: %d findings\n", findings)
		return exitFindings
	}
	fmt.Fprintf(w, "tierreport: every test of run %s printed its tier line\n", mode)
	return exitOK
}

// notRunFindings: a test that did not run for a reason this run does not accept is a finding. On
// the PC the gate knows what the namespace tier needs (docs/DEVELOPMENT.md: newuidmap, the
// subordinate range, user namespaces), so a Users bed that ends "not run" there is a fault of the
// code, not of the environment, and must not leave the run green (brief F-06 5.7.3).
func notRunFindings(a checkArgs, rows []tier.Row, w io.Writer) int {
	n, accepted := 0, 0
	for _, r := range rows {
		switch {
		case r.Result != "not-run":
		case slices.Contains(a.allowNotRun, r.Reason):
			fmt.Fprintf(w, "ACCEPTED NOT-RUN: %s %s (%s: %s)\n", r.Package, r.Test, r.Reason, r.Detail)
			accepted++
		default:
			fmt.Fprintf(w, "FINDING: %s %s did not run (%s: %s); run %s accepts %s\n", r.Package, r.Test, r.Reason, r.Detail, a.mode, acceptedText(a.allowNotRun))
			n++
		}
	}
	fmt.Fprintf(w, "run %s: %d tests not run for an accepted reason (%s)\n", a.mode, accepted, acceptedText(a.allowNotRun))
	return n
}

func acceptedText(rs []tier.Reason) string {
	if len(rs) == 0 {
		return "no not-run reason"
	}
	parts := make([]string, len(rs))
	for i, r := range rs {
		parts[i] = string(r)
	}
	return "only " + strings.Join(parts, ", ")
}

// parseReasons reads -allow-notrun: a comma-separated list of known reasons (empty: none).
func parseReasons(v string) ([]tier.Reason, error) {
	if v == "" {
		return nil, nil
	}
	var out []tier.Reason
	for _, p := range strings.Split(v, ",") {
		if !slices.Contains(tier.Reasons(), tier.Reason(p)) {
			return nil, fmt.Errorf("-allow-notrun: %q is not a not-run reason", p)
		}
		out = append(out, tier.Reason(p))
	}
	return out, nil
}

func writeTSV(path string, rows []tier.Row) error {
	var b bytes.Buffer
	if err := tier.WriteTSV(&b, rows); err != nil {
		return err
	}
	return os.WriteFile(filepath.Clean(path), b.Bytes(), 0o600)
}

// declaredTest is one test that hermeticcheck -list-tier names.
type declaredTest struct{ pkg, test string }

// listLine is one line of hermeticcheck -list-tier: an import path and ^(TestA|TestB)$.
var listLine = regexp.MustCompile(`^(\S+)\t\^\(([A-Za-z0-9_|]+)\)\$$`)

func readList(path string) ([]declaredTest, error) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	var out []declaredTest
	for i, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		if line == "" {
			continue
		}
		m := listLine.FindStringSubmatch(line)
		if m == nil {
			return nil, fmt.Errorf("line %d is not of the form <import path><TAB>^(TestA|TestB)$", i+1)
		}
		for _, name := range strings.Split(m[2], "|") {
			out = append(out, declaredTest{m[1], name})
		}
	}
	return out, nil
}
