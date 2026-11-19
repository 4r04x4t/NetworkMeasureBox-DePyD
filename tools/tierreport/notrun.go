package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// tsvColumns is the header tier.WriteTSV writes; notrun reads exactly that.
const tsvColumns = "package\ttest\ttier\tresult\treason\tdetail\tfeature\tprofile\timage\taccel\tkernel\tsimulated"

// idPattern finds requirement and fault ids.
var idPattern = regexp.MustCompile(`\b(?:REQ-[A-Z]{2}-[0-9]{4}|KF-[0-9]{4})\b`)

// notRunRow is what the table shows of one row of testbed.tsv.
type notRunRow struct {
	pkg, test, tier, reason, detail, profile string
}

func notRun(briefs string, tsvs []string, stdout, stderr io.Writer) int {
	rows, err := readNotRunAll(tsvs)
	if err != nil {
		fmt.Fprintf(stderr, "tierreport: %v\n", err)
		return exitError
	}
	tsv := strings.Join(tsvs, ", ")
	if len(rows) == 0 {
		fmt.Fprintf(stdout, "Not run: none (%s)\n", tsv)
		return exitOK
	}
	lines, err := briefLines(briefs)
	if err != nil {
		fmt.Fprintf(stderr, "tierreport: %s: %v\n", briefs, err)
		return exitError
	}
	fmt.Fprintf(stdout, "Not run (%s; never counted as passed):\n", tsv)
	fmt.Fprintln(stdout, "tier\tpackage\ttest\treason\tdetail\tprofile\tids the briefs name with the test")
	for _, r := range rows {
		ids := idsFor(lines, r.test)
		if ids == "" {
			ids = "none named"
		}
		fmt.Fprintf(stdout, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.tier, r.pkg, r.test, r.reason, r.detail, r.profile, ids)
	}
	fmt.Fprintf(stdout, "%d tests not run: the ids named with them stay without proof in this gate (work plan 2.4)\n", len(rows))
	return exitOK
}

// readNotRunAll returns the not-run rows of the files, without the tests that a file shows as
// passed or failed, each test once.
func readNotRunAll(paths []string) ([]notRunRow, error) {
	var all []notRunRow
	ran := map[string]bool{}
	for _, p := range paths {
		rows, done, err := readNotRun(p)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		all = append(all, rows...)
		for k := range done {
			ran[k] = true
		}
	}
	var out []notRunRow
	seen := map[string]bool{}
	for _, r := range all {
		k := r.pkg + " " + r.test
		if !ran[k] && !seen[k] {
			seen[k] = true
			out = append(out, r)
		}
	}
	return out, nil
}

// readNotRun returns the rows of a testbed.tsv whose result is not-run, and the tests it shows as
// passed or failed.
func readNotRun(path string) ([]notRunRow, map[string]bool, error) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, nil, err
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if lines[0] != tsvColumns {
		return nil, nil, fmt.Errorf("the first line is not the testbed.tsv header")
	}
	var out []notRunRow
	done := map[string]bool{}
	for i, line := range lines[1:] {
		c := strings.Split(line, "\t")
		if len(c) != strings.Count(tsvColumns, "\t")+1 {
			return nil, nil, fmt.Errorf("line %d: want %d columns, found %d", i+2, strings.Count(tsvColumns, "\t")+1, len(c))
		}
		switch c[3] {
		case "not-run":
			out = append(out, notRunRow{pkg: c[0], test: c[1], tier: c[2], reason: c[4], detail: c[5], profile: c[7]})
		case "pass", "fail":
			done[c[0]+" "+c[1]] = true
		}
	}
	return out, done, nil
}

// briefLines returns the lines of every Markdown file in the folder.
func briefLines(dir string) ([]string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	entries, err := os.ReadDir(filepath.Clean(dir))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if !e.Type().IsRegular() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		data, err := root.ReadFile(e.Name())
		if err != nil {
			return nil, err
		}
		out = append(out, strings.Split(string(data), "\n")...)
	}
	return out, nil
}

// idsFor returns the ids on the lines that name the test in backquotes, sorted, comma-separated.
func idsFor(lines []string, test string) string {
	quoted := "`" + test + "`"
	set := map[string]bool{}
	for _, l := range lines {
		if !strings.Contains(l, quoted) {
			continue
		}
		for _, id := range idPattern.FindAllString(l, -1) {
			set[id] = true
		}
	}
	ids := make([]string, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return strings.Join(ids, ",")
}
