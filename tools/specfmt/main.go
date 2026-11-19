// Command specfmt writes the spec files of a repository in the canonical layout of F-04.md 1.3
// point 2 (brief F-07 4.6): two-space indentation, one member or element per line except
// one-line scalar arrays of at most 120 columns, members sorted by name unless the meta-schema
// gives an x-order, arrays sorted by the meta-schema's x-sort-by, strings escaped only where JSON
// requires it, numbers in their one canonical form, LF line ends and a final newline. Every input
// is decoded strictly first (the profile of point 1), so a file that breaks the profile is
// listed, never rewritten.
//
// Usage: specfmt [-root DIR] [-check] [FILE...]
//
// Without FILE, every .json spec file under the spec roots (spec/, data/countries/) that is not
// content under test. With -check nothing is written and every file that differs is listed,
// one per line (a control character in a name is written as an escape, tools/speccheck/report).
// Only files of the repository are read or written, and no link is followed.
// Exit status: 0 every file canonical (or rewritten), 1 a file differs (-check) or cannot be laid
// out, 2 a usage error or a tree that cannot be read.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"

	"nmb/tools/speccheck/report"
	"nmb/tools/speccheck/schema"
	"nmb/tools/speccheck/specfs"
	"nmb/tools/speccheck/specjson"
	"nmb/tools/speccheck/speclimits"
	"nmb/tools/speccheck/spectree"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("specfmt", flag.ContinueOnError)
	fs.SetOutput(stderr)
	root := fs.String("root", ".", "the repository root")
	check := fs.Bool("check", false, "write nothing; list every file that differs from its canonical layout")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	repo, err := specfs.Open(*root)
	if err != nil {
		fmt.Fprintln(stderr, "specfmt:", report.Field(err.Error()))
		return 2
	}
	defer repo.Close()
	res, err := Format(repo, fs.Args(), !*check)
	if err != nil {
		fmt.Fprintln(stderr, "specfmt:", report.Field(err.Error()))
		return 2
	}
	for _, p := range res.Differ {
		fmt.Fprint(stdout, report.Line(p))
	}
	for _, e := range res.Errors {
		fmt.Fprint(stdout, report.Line(e))
	}
	verb := "rewritten"
	if *check {
		verb = "differ from the canonical layout"
	}
	fmt.Fprintf(stderr, "specfmt: %d files, %d %s, %d cannot be laid out\n", res.Files, len(res.Differ), verb, len(res.Errors))
	if len(res.Errors) > 0 || (*check && len(res.Differ) > 0) {
		return 1
	}
	return 0
}

// Result is what one run found: the files looked at, those that differ (rewritten unless only
// checked) and those that cannot be laid out, with the reason.
type Result struct {
	Files  int
	Differ []string
	Errors []string
}

// noRegistries answers no lookup: the layout needs no cross-reference.
type noRegistries struct{}

func (noRegistries) Lookup(string, string) (bool, bool, error) { return false, false, nil }

// Format lays out the named files (every spec file without names) and, with write, rewrites those
// that differ.
func Format(repo *specfs.Repo, names []string, write bool) (Result, error) {
	t, err := spectree.Load(repo)
	if err != nil {
		return Result{}, err
	}
	set := schema.NewSet(t.Schemas(), noRegistries{}, speclimits.RefDepth)
	var res Result
	for _, p := range targets(t, names, &res) {
		res.Files++
		f := t.ByPath[p]
		out, err := layout(set, f)
		if err != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", p, err))
			continue
		}
		data, err := repo.ReadFile(p, speclimits.SpecFileMax)
		if err != nil {
			return res, err
		}
		if bytes.Equal(data, out) {
			continue
		}
		res.Differ = append(res.Differ, p)
		if write {
			if err := repo.WriteFile(p, out); err != nil {
				return res, err
			}
		}
	}
	return res, nil
}

// targets returns the paths to lay out; a named path that is no spec file, a spec file that did
// not decode and a link under a spec root are errors of the result (a file that decodes but does
// not start with $schema is rewritten so that it does).
func targets(t *spectree.Tree, names []string, res *Result) []string {
	for _, fd := range t.Findings {
		f := t.ByPath[fd.File]
		undecoded := f == nil || (f.Value == nil && !f.Raw)
		if undecoded && (len(names) == 0 || slices.Contains(names, fd.File)) {
			res.Errors = append(res.Errors, fmt.Sprintf("%s: %s", fd.File, fd.Msg))
		}
	}
	var out []string
	if len(names) == 0 {
		for _, f := range t.Spec() {
			out = append(out, f.Path)
		}
		return out
	}
	for _, n := range names {
		if f := t.ByPath[n]; f == nil || f.Value == nil {
			res.Errors = append(res.Errors, fmt.Sprintf("%s: not a decoded spec file under the spec roots", n))
			continue
		}
		out = append(out, n)
	}
	return out
}

// layout writes one decoded file canonically, with the hints of its meta-schema.
func layout(set *schema.Set, f *spectree.File) ([]byte, error) {
	if f.Meta == "" || set.Doc(f.Meta) == nil {
		return nil, fmt.Errorf("no meta-schema to lay it out by (its $schema names %q)", f.Meta)
	}
	r := set.Validate(f.Path, f.Value, f.Meta)
	return specjson.Canonical(f.Value, r.Hints)
}
