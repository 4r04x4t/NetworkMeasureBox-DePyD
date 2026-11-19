package main

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"
)

// runBinaries checks the built nmbd binaries against the list: none may link a module listed
// "test only" (brief F-06 5.10 point 8). go version -m names every module a binary links.
func runBinaries(rows []Row, binaries []string, goCmd goRunner, stdout, stderr io.Writer) int {
	if len(binaries) == 0 {
		_, _ = fmt.Fprintln(stderr, "depcheck: nmbd needs the built binaries")
		return exitError
	}
	repo, err := filepath.Abs(".")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "depcheck: %v\n", err)
		return exitError
	}
	found := 0
	for _, b := range binaries {
		out, err := goCmd(repo, "version", "-m", b)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "depcheck: %v\n", err)
			return exitError
		}
		deps := linkedModules(string(out))
		problems := TestOnlyLinked(rows, deps, b)
		for _, p := range problems {
			_, _ = fmt.Fprintln(stdout, p)
		}
		found += len(problems)
		_, _ = fmt.Fprintf(stdout, "depcheck: %s links %d modules, %d of them listed %q\n", b, len(deps), len(problems), useTestOnly)
	}
	if found > 0 {
		return exitProblems
	}
	return exitOK
}

// linkedModules returns the modules of the dep lines of go version -m output.
func linkedModules(out string) []Require {
	var deps []Require
	for _, l := range strings.Split(out, "\n") {
		f := strings.Split(strings.TrimSpace(l), "\t")
		if len(f) >= 3 && f[0] == "dep" {
			deps = append(deps, Require{Path: f[1], Version: f[2]})
		}
	}
	return deps
}

// TestOnlyLinked returns one problem for every linked module that a module row lists "test only".
func TestOnlyLinked(rows []Row, deps []Require, binary string) []string {
	var p []string
	for _, d := range deps {
		for _, r := range rows {
			if r.Kind == kindModule && r.Module == d.Path && r.Use == useTestOnly {
				p = append(p, fmt.Sprintf("line %d: %s %s is listed %q, but %s links it (%s); a product import makes it %q in the same commit",
					r.Line, r.Module, r.Version, useTestOnly, binary, d.Version, useBuiltIn))
			}
		}
	}
	return p
}
