package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// The three committed text files of internal/sandbox (brief RT-1043a3 5.3) and the generated one.
const (
	allowFile   = "allow_linux_mips.txt"
	reserveFile = "reserve_linux_mips.txt"
	sysnumFile  = "sysnum_linux_mips.txt"
	genFile     = "zallow_linux_mips.go"
	// groupRuntime names the reserve lines taken from the toolchain's sys_linux_mipsx.s.
	groupRuntime = "runtime"
	maxLine      = 512
	maxName      = 40
)

// groups a reserve line may carry.
func knownGroup(g string) bool {
	switch g {
	case groupRuntime, "syscall", "twin", "kernel":
		return true
	}
	return false
}

// validName: a system call name as the kernel tables write it.
func validName(s string) bool {
	if s == "" || len(s) > maxName || (s[0] >= '0' && s[0] <= '9') {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

// reserveEntry is one line of reserve: name, group, reason.
type reserveEntry struct {
	Name, Group, Reason string
}

// lists is the content of the three files.
type lists struct {
	Allow   []string
	Reserve []reserveEntry
	Sysnum  map[string]uint32
}

// dataLines returns the lines that are not empty and not comments, with their line numbers.
func dataLines(r io.Reader, file string, fn func(n int, line string) error) error {
	sc := bufio.NewScanner(r)
	n := 0
	for sc.Scan() {
		n++
		line := sc.Text()
		if len(line) > maxLine {
			return fmt.Errorf("%s:%d: line longer than %d bytes", file, n, maxLine)
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if err := fn(n, line); err != nil {
			return fmt.Errorf("%s:%d: %w", file, n, err)
		}
	}
	return sc.Err()
}

func parseAllow(r io.Reader) ([]string, error) {
	var out []string
	err := dataLines(r, allowFile, func(_ int, line string) error {
		if !validName(line) {
			return fmt.Errorf("not a system call name: %q", line)
		}
		if len(out) > 0 && out[len(out)-1] >= line {
			return fmt.Errorf("%q is not in sorted order or repeated", line)
		}
		out = append(out, line)
		return nil
	})
	return out, err
}

// parseReserve reads "name<TAB>group<TAB>reason"; every line must carry a reason (A3-R14).
func parseReserve(r io.Reader) ([]reserveEntry, error) {
	var out []reserveEntry
	seen := map[string]bool{}
	err := dataLines(r, reserveFile, func(_ int, line string) error {
		f := strings.SplitN(line, "\t", 3)
		if len(f) != 3 {
			return fmt.Errorf("want name, group and reason separated by tabs: %q", line)
		}
		e := reserveEntry{f[0], f[1], strings.TrimSpace(f[2])}
		switch {
		case !validName(e.Name):
			return fmt.Errorf("not a system call name: %q", e.Name)
		case !knownGroup(e.Group):
			return fmt.Errorf("%s: unknown group %q", e.Name, e.Group)
		case e.Reason == "":
			return fmt.Errorf("%s: no reason", e.Name)
		case seen[e.Name]:
			return fmt.Errorf("%s: repeated", e.Name)
		}
		seen[e.Name] = true
		out = append(out, e)
		return nil
	})
	return out, err
}

func parseSysnum(r io.Reader) (map[string]uint32, error) {
	out := map[string]uint32{}
	err := dataLines(r, sysnumFile, func(_ int, line string) error {
		f := strings.Split(line, "\t")
		if len(f) != 2 || !validName(f[0]) {
			return fmt.Errorf("want name<TAB>number: %q", line)
		}
		n, err := strconv.ParseUint(f[1], 10, 32)
		if err != nil || n < 4000 || n > 4999 {
			return fmt.Errorf("%s: %q is not an o32 number", f[0], f[1])
		}
		if _, dup := out[f[0]]; dup {
			return fmt.Errorf("%s: repeated", f[0])
		}
		out[f[0]] = uint32(n)
		return nil
	})
	return out, err
}

func readLists(dir string) (lists, error) {
	var l lists
	open := func(name string, parse func(io.Reader) error) error {
		f, err := openFile(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		return parse(f)
	}
	err := open(allowFile, func(r io.Reader) (e error) { l.Allow, e = parseAllow(r); return })
	if err == nil {
		err = open(reserveFile, func(r io.Reader) (e error) { l.Reserve, e = parseReserve(r); return })
	}
	if err == nil {
		err = open(sysnumFile, func(r io.Reader) (e error) { l.Sysnum, e = parseSysnum(r); return })
	}
	if err != nil {
		return l, err
	}
	return l, l.consistent()
}

// consistent: allow and reserve do not overlap and every name has a number.
func (l lists) consistent() error {
	inAllow := map[string]bool{}
	for _, n := range l.Allow {
		inAllow[n] = true
	}
	var bad []string
	for _, e := range l.Reserve {
		if inAllow[e.Name] {
			bad = append(bad, e.Name+": in both "+allowFile+" and "+reserveFile)
		}
	}
	for _, n := range l.names() {
		if _, ok := l.Sysnum[n]; !ok {
			bad = append(bad, n+": no number in "+sysnumFile)
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("%s", strings.Join(bad, "; "))
	}
	return nil
}

// names is allow plus reserve, sorted.
func (l lists) names() []string {
	out := append([]string{}, l.Allow...)
	for _, e := range l.Reserve {
		out = append(out, e.Name)
	}
	sort.Strings(out)
	return out
}

// generate writes zallow_linux_mips.go: the numbers sorted, each with its name.
func generate(l lists) []byte {
	type pair struct {
		nr   uint32
		name string
	}
	var ps []pair
	for _, n := range l.names() {
		ps = append(ps, pair{l.Sysnum[n], n})
	}
	sort.Slice(ps, func(i, j int) bool { return ps[i].nr < ps[j].nr })
	var b bytes.Buffer
	b.WriteString("// Code generated by tools/router/seccompgen from " + allowFile + ", " + reserveFile +
		" and " + sysnumFile + "; DO NOT EDIT.\n\npackage sandbox\n\n")
	b.WriteString("// allowList is the o32 numbers the filter allows (allow plus reserve).\n")
	b.WriteString("//\n//nmb:allow-long generated: one line per allowed system call\n")
	b.WriteString("func allowList() []uint32 {\n\treturn []uint32{\n")
	for _, p := range ps {
		fmt.Fprintf(&b, "\t\t%d, // %s\n", p.nr, p.name)
	}
	b.WriteString("\t}\n}\n")
	return b.Bytes()
}
