// Command tierreport turns the test bed's tier lines into the gate's records (brief F-06 5.7.3,
// 5.4.1 (c), 5.10 points 1 and 6). It stands in for tools/testbed-report, which belongs to
// tools/guestrun (part F-06c) and does not exist yet, and it reads the lines with the test bed's
// own parser (tier.Report, tier.WriteTSV), so there is one reading of them.
//
// Usage:
//
//	tierreport check -mode netns [-list LIST] [-box] [-allow-notrun REASONS] -tsv OUT JSON
//	tierreport declared -list LIST JSON
//	tierreport notrun -briefs DIR TSV...
//
// check prints the go test -json stream in the file JSON as text, writes its rows to OUT
// (testbed.tsv) and fails when a test of the namespace run ran without its NMB-TIER netns line,
// or when a test that LIST (the output of hermeticcheck -list-tier) declares has no result in
// the stream (a skip without its NMB-NOT-RUN line has none either), or when a test did not run for
// a reason that is not in REASONS (comma-separated; default none): on the PC the gate knows what
// the tier needs, so a not-run there is a finding unless the run accepts its reason. With -box (a
// run in box mode) it also fails when no test passed: box mode that makes no bed proves nothing.
//
// declared reads the go test -json stream of a unit-tier run and fails when a test declared the
// namespace tier at run time (its NMB-NOT-RUN line says tier=netns, reason tier-not-in-run) but
// LIST (hermeticcheck -list-tier netns) does not name it: run N, which runs only LIST, would
// never run that test (a tier.Need call that the source analysis does not see).
//
// notrun prints the tests of the TSV files that did not run, with tier, reason, detail and
// profile, and the requirement and fault ids that the briefs in DIR name on a line with the test:
// those ids stay without proof (work plan 2.4). A test that did not run is never counted as
// passed; one that did not run in one file but passed or failed in another (run N and run
// N-arm) is not listed.
//
// Exit status: 0 nothing found, 1 findings, 2 usage or read error.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
)

const (
	exitOK       = 0
	exitFindings = 1
	exitError    = 2
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: tierreport check -mode netns [-list LIST] [-box] [-allow-notrun REASONS] -tsv OUT JSON | declared -list LIST JSON | notrun -briefs DIR TSV...")
		return exitError
	}
	switch args[0] {
	case "check":
		return runCheck(args[1:], stdout, stderr)
	case "declared":
		return runDeclared(args[1:], stdout, stderr)
	case "notrun":
		return runNotRun(args[1:], stdout, stderr)
	}
	fmt.Fprintf(stderr, "tierreport: unknown command %q\n", args[0])
	return exitError
}

func runCheck(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("tierreport check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	mode := fs.String("mode", "", "the tier of the run: netns or guest")
	list := fs.String("list", "", "hermeticcheck -list-tier output: the tests the run must show")
	out := fs.String("tsv", "", "testbed.tsv to write")
	box := fs.Bool("box", false, "the run was in box mode: fail when no test passed")
	allow := fs.String("allow-notrun", "", "comma-separated not-run reasons the run accepts (default: none)")
	if err := fs.Parse(args); err != nil || fs.NArg() != 1 || *out == "" {
		fmt.Fprintln(stderr, checkUsage)
		return exitError
	}
	if *mode != "netns" && *mode != "guest" {
		fmt.Fprintf(stderr, "tierreport: -mode %q: want netns or guest\n", *mode)
		return exitError
	}
	reasons, err := parseReasons(*allow)
	if err != nil {
		fmt.Fprintf(stderr, "tierreport: %v\n", err)
		return exitError
	}
	return check(checkArgs{mode: *mode, list: *list, tsv: *out, json: fs.Arg(0), box: *box, allowNotRun: reasons}, stdout, stderr)
}

const checkUsage = "usage: tierreport check -mode netns [-list LIST] [-box] [-allow-notrun REASONS] -tsv OUT JSON"

func runDeclared(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("tierreport declared", flag.ContinueOnError)
	fs.SetOutput(stderr)
	list := fs.String("list", "", "hermeticcheck -list-tier netns output")
	if err := fs.Parse(args); err != nil || fs.NArg() != 1 || *list == "" {
		fmt.Fprintln(stderr, "usage: tierreport declared -list LIST JSON")
		return exitError
	}
	return declared(*list, fs.Arg(0), stdout, stderr)
}

func runNotRun(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("tierreport notrun", flag.ContinueOnError)
	fs.SetOutput(stderr)
	briefs := fs.String("briefs", "", "folder of the package briefs (docs/briefs)")
	if err := fs.Parse(args); err != nil || fs.NArg() < 1 || *briefs == "" {
		fmt.Fprintln(stderr, "usage: tierreport notrun -briefs DIR TSV...")
		return exitError
	}
	return notRun(*briefs, fs.Args(), stdout, stderr)
}
