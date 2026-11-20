package main

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// linked (second narrow round, finding 2), the reverse of justify: every system call the
// router programs can issue, as the scan of their linked code shows it, against the filter.
// A number that is linked but not allowed must be reviewed in linkedFile, function by
// function; so must a site whose number is not a constant. A reviewed line that matches no
// site any more is an error too, so the file never keeps a reason for code that is gone.

const (
	linkedFile = "linked_refused_linux_mips.txt"
	linkedCols = 3
)

// refusedKey is one reviewed pair: the call (its name, its number when the table has no name,
// or "?" for a number that is not a constant) and the function that issues it.
type refusedKey struct {
	Call, Func string
}

func validCall(s string) bool {
	if s == unresolved || validName(s) {
		return true
	}
	_, err := strconv.ParseUint(s, 10, 32)
	return err == nil
}

// parseLinked reads "call<TAB>function<TAB>reason".
func parseLinked(r io.Reader) (map[refusedKey]string, error) {
	out := map[refusedKey]string{}
	err := dataLines(r, linkedFile, func(_ int, line string) error {
		f := strings.Split(line, "\t")
		if len(f) != linkedCols || !validCall(f[0]) || f[1] == "" || strings.TrimSpace(f[1]) != f[1] || strings.TrimSpace(f[2]) == "" {
			return fmt.Errorf("want call, function and reason separated by tabs: %q", line)
		}
		k := refusedKey{f[0], f[1]}
		if _, dup := out[k]; dup {
			return fmt.Errorf("%s in %s: repeated", k.Call, k.Func)
		}
		out[k] = strings.TrimSpace(f[2])
		return nil
	})
	return out, err
}

// linkedCall is one call of the listing: who issues it and how the filter answers.
type linkedCall struct {
	Call    string
	Allowed bool
	Funcs   []string
}

// linkedCalls groups the sites by call. The name is the table's; a number the table lacks
// (the filter answers ENOSYS) keeps its number, a site without a constant is "?".
func linkedCalls(l lists, found []finding) []linkedCall {
	names := map[uint32]string{}
	for name, nr := range l.Sysnum {
		names[nr] = name
	}
	allowed := map[string]bool{}
	for _, n := range l.names() {
		allowed[n] = true
	}
	funcs := map[string]map[string]bool{}
	for _, f := range found {
		if f.Kind != kindSite {
			continue
		}
		call := unresolved
		if f.Known {
			call = strconv.FormatUint(uint64(f.Nr), 10)
		}
		if name, ok := names[f.Nr]; ok && f.Known {
			call = name
		}
		if funcs[call] == nil {
			funcs[call] = map[string]bool{}
		}
		funcs[call][f.Func] = true
	}
	out := make([]linkedCall, 0, len(funcs))
	for call, fs := range funcs {
		out = append(out, linkedCall{Call: call, Allowed: allowed[call], Funcs: sortedKeys(fs)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Call < out[j].Call })
	return out
}

// linkedProblems compares the refused calls with the reviewed pairs, both ways.
func linkedProblems(calls []linkedCall, reviewed map[refusedKey]string) []string {
	var p []string
	seen := map[refusedKey]bool{}
	for _, c := range calls {
		if c.Allowed {
			continue
		}
		for _, fn := range c.Funcs {
			k := refusedKey{c.Call, fn}
			seen[k] = true
			if _, ok := reviewed[k]; ok {
				continue
			}
			what := "is linked but the filter refuses it"
			if c.Call == unresolved {
				what = "issues a system call whose number is not a constant"
			}
			p = append(p, fmt.Sprintf("%s in %s %s: allow the call with its source, remove the caller, or review the pair in %s",
				c.Call, fn, what, linkedFile))
		}
	}
	for k := range reviewed {
		if !seen[k] {
			p = append(p, fmt.Sprintf("%s names %s in %s, which no scanned program has as a refused call any more: delete the line", linkedFile, k.Call, k.Func))
		}
	}
	sort.Strings(p)
	return p
}

func cmdLinked(o options, out io.Writer) error {
	l, err := readLists(o.dir)
	if err != nil {
		return err
	}
	f, err := openFile(filepath.Join(o.dir, linkedFile))
	if err != nil {
		return err
	}
	reviewed, err := parseLinked(f)
	_ = f.Close()
	if err != nil {
		return err
	}
	found, _, err := readFindings(o.sites)
	if err != nil {
		return err
	}
	calls := linkedCalls(l, found)
	refused := 0
	for _, c := range calls {
		answer := "allowed"
		if !c.Allowed {
			answer = "REFUSED"
			refused++
		}
		fmt.Fprintf(out, "%s\t%s\t%s\n", c.Call, answer, strings.Join(c.Funcs, " "))
	}
	if p := linkedProblems(calls, reviewed); len(p) > 0 {
		return errors.New(strings.Join(p, "\n"))
	}
	fmt.Fprintf(out, "%d linked calls in %d listings: %d allowed, %d refused and reviewed in %s\n",
		len(calls), len(o.sites), len(calls)-refused, refused, linkedFile)
	return nil
}
