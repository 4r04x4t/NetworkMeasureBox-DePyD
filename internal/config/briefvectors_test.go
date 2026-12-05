package config

import (
	"encoding/json"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// vectorGroups are the folders of spec/vectors/config a brief name can point to.
var vectorGroups = []string{"load", "types", "keys", "mark", "save", "bootcopy", "import", "migrate", "rules",
	"pyread", "arch", "revert", "bridge", "identity", "req", "pymask"}

// TestBriefVectorsExist: every vector name `group/name` the C-01 briefs cite (section 6.1, the
// KF table and the rest) has a vector, by file (group/name.json, or a folder group/name/) or by
// id (config.<op>.<name> inside group/), or is listed as declared in the scope file. A cited
// name without either fails: this is the completeness proof of brief 6.1.
func TestBriefVectorsExist(t *testing.T) {
	cited := citedVectorNames(t)
	have := vectorNames(t)
	declared := declaredNames(t)
	if len(cited) < 50 {
		t.Fatalf("only %d cited names found: the extraction is broken", len(cited))
	}
	var missing []string
	for _, n := range cited {
		if !have[n] && !slices.Contains(declared, n) {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 {
		t.Fatalf("%d cited vectors have no vector: %s", len(missing), strings.Join(missing, ", "))
	}
}

// citedVectorNames extracts `group/name` (a backticked span, or the brace list form
// `group/` (`a`, `b`)) from docs/briefs/C-01*.md.
func citedVectorNames(t *testing.T) []string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join("..", "..", "docs", "briefs", "C-01*.md"))
	files = append(files, filepath.Join("..", "..", "docs", "briefs", "F-04a.md")) // brief 6.1: "all of F-04a 6.2"
	one := regexp.MustCompile("`(" + strings.Join(vectorGroups, "|") + `)/([a-z0-9][a-z0-9.-]*)` + "`")
	var out []string
	for _, f := range files {
		if strings.HasSuffix(f, "C-01-impl-scope.md") {
			continue
		}
		data, err := os.ReadFile(f) // #nosec G304 -- a brief of this repository
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range one.FindAllStringSubmatch(string(data), -1) {
			if n := m[1] + "/" + m[2]; !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
		out = append(out, braceNames(string(data), out)...)
		out = append(out, listNames(string(data))...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// braceNames reads the form `identity/` (`a`, `b`, ...) of brief 6.1.
func braceNames(text string, seen []string) []string {
	re := regexp.MustCompile("`(" + strings.Join(vectorGroups, "|") + ")/` \\(([^)]*)\\)")
	item := regexp.MustCompile("`([a-z0-9][a-z0-9.-]*)`")
	var out []string
	for _, m := range re.FindAllStringSubmatch(text, -1) {
		for _, it := range item.FindAllStringSubmatch(m[2], -1) {
			if n := m[1] + "/" + it[1]; !slices.Contains(seen, n) {
				out = append(out, n)
			}
		}
	}
	return out
}

// vectorNames are the group/name forms the vector tree holds: files, folders and ids.
func vectorNames(t *testing.T) map[string]bool {
	t.Helper()
	have := map[string]bool{}
	fsys := os.DirFS("../../spec/vectors/config")
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == "." {
			return err
		}
		group, _, _ := strings.Cut(p, "/")
		name := strings.TrimSuffix(path.Base(p), ".json")
		name = strings.TrimSuffix(strings.TrimSuffix(name, ".open"), ".load")
		have[group+"/"+name] = true
		if d.IsDir() || path.Ext(p) != ".json" {
			return nil
		}
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		var f struct {
			Vectors []struct {
				ID string `json:"id"`
			} `json:"vectors"`
		}
		if err := json.Unmarshal(b, &f); err != nil {
			return err
		}
		for _, v := range f.Vectors {
			parts := strings.SplitN(v.ID, ".", 3)
			if len(parts) == 3 {
				have[group+"/"+parts[2]] = true
				have[parts[1]+"/"+parts[2]] = true
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return have
}

// declaredNames are the `group/name` spans of the scope file's declared sections.
func declaredNames(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "briefs", "C-01-impl-scope.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	at := strings.Index(text, "Declared, not a vector:")
	if at < 0 {
		return nil
	}
	re := regexp.MustCompile("`((?:" + strings.Join(vectorGroups, "|") + `)/[a-z0-9][a-z0-9.-]*)` + "`")
	var out []string
	for _, m := range re.FindAllStringSubmatch(text[at:], -1) {
		out = append(out, m[1])
	}
	return out
}

// listNames reads the 6.2 list form of F-04a: a line "- `group/`: `a` (...), `b`, ..." and its
// continuation lines up to the next list item.
func listNames(text string) []string {
	head := regexp.MustCompile("^- `(" + strings.Join(vectorGroups, "|") + ")/`(?: \\([^)]*\\))?:")
	item := regexp.MustCompile("`([a-z0-9][a-z0-9.-]*)`")
	var out []string
	group := ""
	depth := 0
	for _, line := range strings.Split(text, "\n") {
		if m := head.FindStringSubmatch(line); m != nil {
			group, depth = m[1], 0
			line = line[len(m[0]):]
		} else if strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "#") || strings.TrimSpace(line) == "" {
			group = ""
		}
		if group == "" {
			continue
		}
		var kept string
		kept, depth = stripParens(line, depth)
		for _, it := range item.FindAllStringSubmatch(kept, -1) {
			out = append(out, group+"/"+it[1])
		}
	}
	return out
}

// stripParens drops parenthesised remarks, which name keys and codes, not vectors; depth carries
// a remark over line ends.
func stripParens(s string, depth int) (string, int) {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '(':
			depth++
		case r == ')' && depth > 0:
			depth--
		case depth == 0:
			b.WriteRune(r)
		}
	}
	return b.String(), depth
}
