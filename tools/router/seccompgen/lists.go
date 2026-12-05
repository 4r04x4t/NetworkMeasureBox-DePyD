package main

import (
	"bufio"
	"bytes"
	"fmt"
	"go/format"
	"io"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// The four committed text files of internal/sandbox (brief RT-1043a3 5.3) and the generated one.
const (
	allowFile   = "allow_linux_mips.txt"
	reserveFile = "reserve_linux_mips.txt"
	noSysFile   = "nosys_linux_mips.txt"
	sysnumFile  = "sysnum_linux_mips.txt"
	genFile     = "zallow_linux_mips.go"
	// groupRuntime names the reserve lines taken from the toolchain's sys_linux_mipsx.s;
	// groupSyscall the ones a function of Go's syscall packages issues; groupKernel the calls
	// the kernel issues itself.
	groupRuntime = "runtime"
	groupSyscall = "syscall"
	groupKernel  = "kernel"
	reserveCols  = 4
	noSysCols    = 2
	maxLine      = 512
	maxName      = 40
)

// groups a reserve line may carry.
func knownGroup(g string) bool {
	switch g {
	case groupRuntime, groupSyscall, groupKernel:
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

// reserveEntry is one line of reserve: name, group, source, reason. The source is what
// justify checks (justify.go): a toolchain file for the runtime group, "file#symbol" for the
// syscall group, the word kernel for the kernel group.
type reserveEntry struct {
	Name, Group, Source, Reason string
}

// noSysEntry is one line of nosys: a call the kernel has that the filter answers ENOSYS.
type noSysEntry struct {
	Name, Reason string
}

// lists is the content of the four files.
type lists struct {
	Allow   []string
	Reserve []reserveEntry
	NoSys   []noSysEntry
	Sysnum  map[string]uint32
	// T is the architecture the lists are for; the zero value is the router's (mips).
	T target
	// Unused is the names of the toolchain's runtime files the runtime group leaves out
	// (target.unusedFile; always empty for mips).
	Unused []noSysEntry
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

func parseAllow(r io.Reader) ([]string, error) { return parseAllowAs(r, allowFile) }

func parseAllowAs(r io.Reader, file string) ([]string, error) {
	var out []string
	err := dataLines(r, file, func(_ int, line string) error {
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

// parseReserve reads "name<TAB>group<TAB>source<TAB>reason"; every line must carry a source
// and a reason (A3-R14).
func parseReserve(r io.Reader) ([]reserveEntry, error) { return parseReserveAs(r, reserveFile) }

func parseReserveAs(r io.Reader, file string) ([]reserveEntry, error) {
	var out []reserveEntry
	seen := map[string]bool{}
	err := dataLines(r, file, func(_ int, line string) error {
		f := strings.SplitN(line, "\t", reserveCols)
		if len(f) != reserveCols {
			return fmt.Errorf("want name, group, source and reason separated by tabs: %q", line)
		}
		e := reserveEntry{f[0], f[1], strings.TrimSpace(f[2]), strings.TrimSpace(f[3])}
		switch {
		case !validName(e.Name):
			return fmt.Errorf("not a system call name: %q", e.Name)
		case !knownGroup(e.Group):
			return fmt.Errorf("%s: unknown group %q", e.Name, e.Group)
		case e.Source == "" || strings.ContainsAny(e.Source, " \t"):
			return fmt.Errorf("%s: no source, or a source with a space", e.Name)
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

// parseNoSys reads "name<TAB>reason".
func parseNoSys(r io.Reader) ([]noSysEntry, error) { return parseNoSysAs(r, noSysFile) }

func parseNoSysAs(r io.Reader, file string) ([]noSysEntry, error) {
	var out []noSysEntry
	seen := map[string]bool{}
	err := dataLines(r, file, func(_ int, line string) error {
		f := strings.SplitN(line, "\t", noSysCols)
		if len(f) != noSysCols || !validName(f[0]) || strings.TrimSpace(f[1]) == "" || seen[f[0]] {
			return fmt.Errorf("want a new name and a reason separated by a tab: %q", line)
		}
		seen[f[0]] = true
		out = append(out, noSysEntry{f[0], strings.TrimSpace(f[1])})
		return nil
	})
	return out, err
}

func parseSysnum(r io.Reader) (map[string]uint32, error) { return parseSysnumFor(r, target{}) }

// parseSysnumFor reads "name<TAB>number"; every number must lie in the target's range.
func parseSysnumFor(r io.Reader, t target) (map[string]uint32, error) {
	out := map[string]uint32{}
	lo, hi := t.numbers()
	err := dataLines(r, t.file(sysnumFile), func(_ int, line string) error {
		f := strings.Split(line, "\t")
		if len(f) != 2 || !validName(f[0]) {
			return fmt.Errorf("want name<TAB>number: %q", line)
		}
		n, err := strconv.ParseUint(f[1], 10, 32)
		if err != nil || n < uint64(lo) || n > uint64(hi) {
			return fmt.Errorf("%s: %q is not %s number", f[0], f[1], t.abi())
		}
		if _, dup := out[f[0]]; dup {
			return fmt.Errorf("%s: repeated", f[0])
		}
		out[f[0]] = uint32(n)
		return nil
	})
	return out, err
}

func readLists(dir string) (lists, error) { return readListsFor(dir, target{}) }

// readListsFor reads the files of one architecture.
func readListsFor(dir string, t target) (lists, error) {
	l := lists{T: t}
	open := func(name string, parse func(io.Reader) error) error {
		f, err := openFile(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		return parse(f)
	}
	err := open(t.file(allowFile), func(r io.Reader) (e error) { l.Allow, e = parseAllowAs(r, t.file(allowFile)); return })
	if err == nil {
		err = open(t.file(reserveFile), func(r io.Reader) (e error) { l.Reserve, e = parseReserveAs(r, t.file(reserveFile)); return })
	}
	if err == nil {
		err = open(t.file(noSysFile), func(r io.Reader) (e error) { l.NoSys, e = parseNoSysAs(r, t.file(noSysFile)); return })
	}
	if err == nil {
		err = open(t.file(sysnumFile), func(r io.Reader) (e error) { l.Sysnum, e = parseSysnumFor(r, t); return })
	}
	if err == nil && t.unusedFile() != "" {
		err = open(t.unusedFile(), func(r io.Reader) (e error) { l.Unused, e = parseNoSysAs(r, t.unusedFile()); return })
	}
	if err != nil {
		return l, err
	}
	return l, l.consistent()
}

// consistent: allow, reserve and nosys do not overlap and every name has a number.
func (l lists) consistent() error {
	inAllow := map[string]bool{}
	for _, n := range l.Allow {
		inAllow[n] = true
	}
	var bad []string
	for _, e := range l.Reserve {
		if inAllow[e.Name] {
			bad = append(bad, e.Name+": in both "+l.T.file(allowFile)+" and "+l.T.file(reserveFile))
		}
	}
	allowed := map[string]bool{}
	for _, n := range l.names() {
		allowed[n] = true
		if _, ok := l.Sysnum[n]; !ok {
			bad = append(bad, n+": no number in "+l.T.file(sysnumFile))
		}
	}
	for _, e := range l.NoSys {
		if allowed[e.Name] {
			bad = append(bad, e.Name+": allowed and in "+l.T.file(noSysFile))
		}
		if _, ok := l.Sysnum[e.Name]; !ok {
			bad = append(bad, e.Name+": no number in "+l.T.file(sysnumFile)+" (the filter answers ENOSYS without a line)")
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

// knownRanges is the numbers of the kernel's table as ascending ranges.
func (l lists) knownRanges() [][2]uint32 {
	nrs := make([]uint32, 0, len(l.Sysnum))
	for _, nr := range l.Sysnum {
		nrs = append(nrs, nr)
	}
	sort.Slice(nrs, func(i, j int) bool { return nrs[i] < nrs[j] })
	var out [][2]uint32
	for _, nr := range nrs {
		if n := len(out); n > 0 && out[n-1][1]+1 >= nr {
			out[n-1][1] = nr
			continue
		}
		out = append(out, [2]uint32{nr, nr})
	}
	return out
}

type numbered struct {
	nr   uint32
	name string
}

func (l lists) numbered(names []string) []numbered {
	ps := make([]numbered, 0, len(names))
	for _, n := range names {
		ps = append(ps, numbered{l.Sysnum[n], n})
	}
	sort.Slice(ps, func(i, j int) bool { return ps[i].nr < ps[j].nr })
	return ps
}

func writeNumbers(b *bytes.Buffer, fn string, ps []numbered) {
	b.WriteString("func " + fn + "() []uint32 {\n\treturn []uint32{\n")
	for _, p := range ps {
		fmt.Fprintf(b, "\t\t%d, // %s\n", p.nr, p.name)
	}
	b.WriteString("\t}\n}\n")
}

// generate writes the generated file (zallow_linux_mips.go for the router): the numbers sorted,
// each with its name.
func generate(l lists) []byte {
	t := l.T
	var b bytes.Buffer
	b.WriteString("// Code generated by tools/router/seccompgen from " + t.file(allowFile) + ", " + t.file(reserveFile) +
		", " + t.file(noSysFile) + " and " + t.file(sysnumFile) + "; DO NOT EDIT.\n\npackage sandbox\n\n")
	b.WriteString("// allowList is the " + t.numberWord() + " numbers the filter allows (allow plus reserve).\n")
	b.WriteString("//\n//nmb:allow-long generated: one line per allowed system call\n")
	writeNumbers(&b, "allowList", l.numbered(l.names()))
	b.WriteString("\n// noSysList is the numbers the kernel has that the filter answers ENOSYS (" + t.file(noSysFile) + ").\n")
	var noSys []string
	for _, e := range l.NoSys {
		noSys = append(noSys, e.Name)
	}
	writeNumbers(&b, "noSysList", l.numbered(noSys))
	b.WriteString("\n// knownRanges is the numbers " + t.file(sysnumFile) + " has; a number outside gets ENOSYS.\n")
	b.WriteString("func knownRanges() []numRange {\n\treturn []numRange{\n")
	for _, r := range l.knownRanges() {
		fmt.Fprintf(&b, "\t\t{%d, %d},\n", r[0], r[1])
	}
	b.WriteString("\t}\n}\n")
	// gofmt's layout: the comments of numbers of unequal width are aligned (the o32 numbers
	// all have four digits, so the router's file is the same bytes either way).
	if out, err := format.Source(b.Bytes()); err == nil {
		return out
	}
	return b.Bytes()
}
