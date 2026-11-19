package main

import (
	"path"
	"regexp"
	"slices"
	"strings"

	"nmb/tools/speccheck/schema"
)

// Codes of the shared check.
const (
	codeSharedCode      = "shared_code"
	codeSharedGenerated = "shared_generated"
	codeSharedRead      = "shared_read"
)

// sharedRoots are shared as they are by both code bases (roadmap 6B.8 point 7, brief F-07 4.11):
// they hold no file of either code base's language and no generated code (T-SHARE-1).
func sharedRoots() []string { return []string{"spec", "web", "data/countries"} }

// codeFile reports a file of the Go or the C code base by its name: sources, objects and build
// files.
func codeFile(p string) bool {
	name := path.Base(p)
	if slices.Contains([]string{"go.mod", "go.sum", "go.work", "go.work.sum", "Makefile", "GNUmakefile", "makefile",
		"CMakeLists.txt", "meson.build", "Kconfig", "configure"}, name) {
		return true
	}
	return slices.Contains([]string{".go", ".c", ".h", ".s", ".S", ".cc", ".cpp", ".hpp", ".o", ".a", ".so", ".mk", ".cmake", ".ld"}, path.Ext(name))
}

// generatedHead is how far a file is searched for a generated-code header.
const generatedHead = 8 << 10

// sharedFindings walks the shared roots without following links (a link is refused by the
// loader for the spec roots and here for web/).
func sharedFindings(r *run) []schema.Finding {
	var out []schema.Finding
	gen := regexp.MustCompile(`(?m)^\s*(?://|/\*|#)\s*Code generated .* DO NOT EDIT\.`)
	for _, root := range sharedRoots() {
		entries, err := r.tree.Repo.Walk(root)
		if err != nil {
			out = append(out, schema.Finding{Code: codeSharedRead, File: root, Msg: err.Error()})
			continue
		}
		for _, e := range entries {
			switch {
			case e.Link || e.Odd:
				out = append(out, schema.Finding{Code: codeSharedRead, File: e.Path, Msg: "a link or an odd entry in a shared root"})
			case codeFile(e.Path):
				out = append(out, schema.Finding{Code: codeSharedCode, File: e.Path, Msg: "a file of a code base in a root shared by both"})
			default:
				out = append(out, r.generatedFinding(e.Path, gen)...)
			}
		}
	}
	return out
}

// generatedFinding refuses a file whose head holds a generated-code header (Go's form, and the
// same words in a C or shell comment); an unreadable file is refused too.
func (r *run) generatedFinding(p string, gen *regexp.Regexp) []schema.Finding {
	head, err := r.tree.Repo.ReadHead(p, generatedHead)
	switch {
	case err != nil:
		return []schema.Finding{{Code: codeSharedRead, File: p, Msg: err.Error()}}
	case gen.Match(head) || strings.Contains(string(head), "@generated"):
		return []schema.Finding{{Code: codeSharedGenerated, File: p, Msg: "generated code lives in the code trees, not in a shared root"}}
	}
	return nil
}
