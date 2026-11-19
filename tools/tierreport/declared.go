package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"nmb/internal/testbed/tier"
)

// declared checks a unit-tier run against run N's list: every test that declared the namespace
// tier at run time must be one that hermeticcheck -list-tier netns names. The run-time line comes
// from tier.Need itself, however the test called it (a helper, a block, a variable), so a
// declaration the source analysis misses is found here instead of the test vanishing from both
// runs (brief F-06 5.4.1 (a), 5.7).
func declared(list, jsonPath string, stdout, stderr io.Writer) int {
	stream, err := os.ReadFile(filepath.Clean(jsonPath))
	if err != nil {
		fmt.Fprintf(stderr, "tierreport: %v\n", err)
		return exitError
	}
	if err := printStream(stream, stdout); err != nil {
		fmt.Fprintf(stderr, "tierreport: %s: %v\n", jsonPath, err)
		return exitError
	}
	sum, err := tier.Report(bytes.NewReader(stream), tier.TierUnit)
	if err != nil {
		fmt.Fprintf(stderr, "tierreport: %s: %v\n", jsonPath, err)
		return exitError
	}
	tests, err := readList(list)
	if err != nil {
		fmt.Fprintf(stderr, "tierreport: %s: %v\n", list, err)
		return exitError
	}
	listed := map[string]bool{}
	for _, d := range tests {
		listed[d.pkg+" "+d.test] = true
	}
	n, findings := 0, 0
	for _, r := range sum.Rows {
		if r.Tier != tier.TierNetns || r.Reason != tier.ReasonTierNotInRun {
			continue
		}
		n++
		if !listed[r.Package+" "+r.Test] {
			fmt.Fprintf(stdout, "FINDING: %s %s declared the netns tier at run time, but hermeticcheck -list-tier netns does not list it: run N would never run it\n", r.Package, r.Test)
			findings++
		}
	}
	fmt.Fprintf(stdout, "\ntierreport: %d tests declared the netns tier at run time; %d are not in run N's list\n", n, findings)
	if findings > 0 {
		return exitFindings
	}
	return exitOK
}
