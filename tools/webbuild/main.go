// Command webbuild builds the Web UI of roadmap 4.4A from the shared sources under web/ into
// the files nmbd embeds (internal/web/ui/dist), after checking them: the constructs a strict
// Content Security Policy forbids, texts without a key, keys missing in a language, and the size
// budgets of the class.
//
// Usage: go run ./tools/webbuild [-web web] [-out internal/web/ui/dist] [-class router] [-testdata DIR] [-check]
// The general build's UI (package U-01-1) is the same build of other sources:
// go run ./tools/webbuild -web web/general -out internal/web/gui/dist -class pc_pi -testdata ""
// (an empty -testdata: no server test holds copies of its files).
// -check builds in memory and compares with what -out holds, and the copies in -testdata with
// their sources (exit 1 when one is stale).
// Exit: 0 built (or up to date), 1 a finding or a stale output, 2 usage or an unreadable source.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("webbuild", flag.ContinueOnError)
	fs.SetOutput(stderr)
	web := fs.String("web", "web", "the shared sources")
	dist := fs.String("out", filepath.Join("internal", "web", "ui", "dist"), "the output folder")
	class := fs.String("class", "router", "the budget class of web/budgets.json")
	testdata := fs.String("testdata", filepath.Join("internal", "web", "lite", "testdata"), "the server tests' copies of shared files")
	check := fs.Bool("check", false, "compare with the output folder instead of writing it")
	if fs.Parse(args) != nil || fs.NArg() != 0 {
		return 2
	}
	src, err := load(*web)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "webbuild: %v\n", err)
		return 2
	}
	src.TrimCSS = *class != "router"
	findings := Check(src)
	out, err := Build(src)
	if err != nil {
		findings = append(findings, err.Error())
	}
	table, first, whole := Sizes(src, out)
	for _, row := range table {
		_, _ = fmt.Fprintf(stdout, "%-44s %7d raw %7d gzip\n", row.Name, row.Raw, row.Gzip)
	}
	_, _ = fmt.Fprintf(stdout, "shell with the largest first page: %d B gzip; whole UI, one language: %d B gzip; all files: %d B\n",
		first, whole, total(out))
	findings = append(findings, CheckBudgets(src, *class, first, whole)...)
	for _, f := range findings {
		_, _ = fmt.Fprintf(stderr, "webbuild: %s\n", f)
	}
	if len(findings) > 0 {
		return 1
	}
	if *check {
		return max(compare(*dist, out, stderr), mirror(*web, *testdata, true, stderr))
	}
	if err := write(*dist, out); err != nil {
		_, _ = fmt.Fprintf(stderr, "webbuild: %v\n", err)
		return 2
	}
	return mirror(*web, *testdata, false, stderr)
}

func total(out Output) int {
	n := 0
	for _, f := range out.Files {
		n += len(f.Gzip)
	}
	return n
}

// compare reports whether dir holds exactly the output.
func compare(dir string, out Output, stderr io.Writer) int {
	stale := func(why string) int {
		_, _ = fmt.Fprintf(stderr, "webbuild: %s is stale (%s): run go run ./tools/webbuild\n", dir, why)
		return 1
	}
	want := map[string]bool{"manifest.json": true}
	for _, f := range out.Files {
		want[f.Name] = true
		have, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(f.Name))) // #nosec G304 -- the tool's own output folder
		if err != nil || !bytes.Equal(have, f.Gzip) {
			return stale(f.Name)
		}
	}
	extra := ""
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if rel, _ := filepath.Rel(dir, p); !want[filepath.ToSlash(rel)] {
			extra = rel
		}
		return nil
	})
	if extra != "" {
		return stale("a file too many: " + extra)
	}
	return 0
}
