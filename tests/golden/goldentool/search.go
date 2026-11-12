package main

import (
	"bufio"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// searchPattern is one name the source search of 5.3 point 6 looks for: host facts that are
// neither frozen nor audited, and SQL that reads SQLite's own clock (5.3 point 6, T-CASE-1).
type searchPattern struct {
	name string
	re   *regexp.Regexp
}

// The function names are searched bare (not only as module.name), so an import under another
// name (import shutil as _sh; _sh.disk_usage) or from-import (from os import statvfs) and a getattr
// with the name as text are hits too; names too common to search bare (os.times) are searched
// with their module, its alias imports and from-imports. File times are the capturing machine's
// wall clock at the moment a file was written (a file the case writes gets the PC's time, not the
// case clock), so the stat fields and os.path functions that read them are searched too (verifier
// F-05a round 2, minor 1); the wall clocks of clock_gettime are frozen instead (nmbcap_freeze.py).
func searchPatterns() []searchPattern {
	names := []struct{ name, expr string }{
		{"file times", `\bst_[amc]time(_ns)?\b|\bst_birthtime\b|\bget[amc]time\b`},
		{"os.statvfs", `\bf?statvfs\b`}, {"shutil.disk_usage", `\bdisk_usage\b`},
		{"os.times", `\bos\.times\b|\bfrom\s+os\s+import\b.*(\btimes\b|\*)`},
		{"import os as", `\bimport\s+os\s+as\b`},
		{"resource.", `\bresource\.[a-z]|\bimport\s+resource\b|\bfrom\s+resource\s+import\b`},
		{"uuid.getnode", `\bgetnode\b`}, {"uuid.uuid1", `\buuid1\b`},
		{"posix.", `(^|[^._a-zA-Z0-9])posix\.[a-z_]|\bimport\s+posix\b|\bfrom\s+posix\s+import\b`},
		{"_socket.", `(^|[^._a-zA-Z0-9])_socket\.[a-z_]|\bimport\s+_socket\b|\bfrom\s+_socket\s+import\b`},
		{"multiprocessing.", `\bmultiprocessing\.[a-z_]|\bimport\s+multiprocessing\b|\bfrom\s+multiprocessing\b`},
		{"psutil", `\bpsutil\b`},
		{"sql 'now'", `'now'|"now"`},
		{"CURRENT_TIMESTAMP", `(?i)\bcurrent_(timestamp|date|time)\b`},
	}
	out := make([]searchPattern, len(names))
	for i, n := range names {
		out[i] = searchPattern{n.name, regexp.MustCompile(n.expr)}
	}
	return out
}

// cmdSearch searches the modules a capture loaded from the export (one relative path per line of
// MODULES) and writes OUT (the group's _search.tsv); a hit that the group's host_fact_allow
// column does not list as path:line:name fails with exit 5.
func cmdSearch(args []string, out io.Writer) error {
	if err := needArgs(args, 4); err != nil {
		return err
	}
	s, err := suite()
	if err != nil {
		return err
	}
	g, ok := s.Groups().ByName[args[0]]
	if !ok {
		return fmt.Errorf("group %q is not in groups.tsv", args[0])
	}
	modules, err := readModules(args[2])
	if err != nil {
		return err
	}
	var rows []string
	bad := 0
	for _, m := range modules {
		hits, err := searchFile(args[1], m)
		if err != nil {
			return err
		}
		for _, h := range hits {
			status := "hit"
			if reason, ok := g.HostFactAllow[h]; ok {
				status = "allowed: " + reason
			} else {
				bad++
			}
			rows = append(rows, strings.ReplaceAll(h, ":", "\t")+"\t"+status)
		}
	}
	return writeSearch(args[3], rows, bad, out)
}

func writeSearch(path string, rows []string, bad int, out io.Writer) error {
	text := "module\tline\tpattern\tstatus\n"
	for _, r := range rows {
		text += r + "\n"
	}
	if err := writeFile(path, []byte(text)); err != nil {
		return err
	}
	fmt.Fprintf(out, "source search: %d hits, %d not allowed\n", len(rows), bad)
	if bad > 0 {
		return errExit{exitSearchHit, fmt.Sprintf("%d source-search hits that groups.tsv does not allow (see %s)", bad, path)}
	}
	return nil
}

// readModules reads the module list: relative paths under the export, sorted, unique.
func readModules(path string) ([]string, error) {
	data, err := readFile(path)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, l := range strings.Split(string(data), "\n") {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		if strings.HasPrefix(l, "/") || strings.Contains(l, "..") {
			return nil, fmt.Errorf("module path %q is not relative to the export", l)
		}
		seen[l] = true
	}
	out := make([]string, 0, len(seen))
	for m := range seen {
		out = append(out, m)
	}
	sort.Strings(out)
	return out, nil
}

// searchFile returns "path:line:pattern" for every hit; comment lines are searched too, so a
// name in a comment needs its allow entry (fail closed).
func searchFile(export, rel string) ([]string, error) {
	f, err := openFile(filepath.Join(export, filepath.FromSlash(rel)))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var hits []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	pats := searchPatterns()
	for n := 1; sc.Scan(); n++ {
		for _, p := range pats {
			if p.re.MatchString(sc.Text()) {
				hits = append(hits, fmt.Sprintf("%s:%d:%s", rel, n, p.name))
			}
		}
	}
	return hits, sc.Err()
}
