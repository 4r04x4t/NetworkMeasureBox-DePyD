package main

import (
	"bytes"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// justify (verifier finding M1): every allowed call needs a source that can be checked, not
// only a sentence. The sources, in the order they are tried:
//
//	trace    the call was seen in a trace after the first seccomp call
//	runtime  the toolchain file named in reserve defines its SYS_ name
//	syscall  the toolchain file named in reserve mentions its SYS_ name, and the function
//	         named after '#' issues this very call in a program built for the router: the
//	         scan of the linked code (scan.go; a build without inlining, so that every
//	         function has its own body) shows a site of that function with this number.
//	         A function that is linked but issues other calls justifies nothing.
//	kernel   the kernel issues the call itself (the fixed set kernelIssued)
//
// An entry with none of them is an error: nothing calls it, so it only widens the filter.

// kernelIssued: restart_syscall is put into the registers by the kernel's signal return path
// (kernel/signal.c, arch/mips/kernel/signal.c); no user-mode call site exists for it.
func kernelIssued(name string) bool { return name == "restart_syscall" }

const sourceSep = "#"

// evidence is what justify can look at.
type evidence struct {
	traced map[string]bool
	srcDir string // GOROOT/src
	// sites: function -> system call number -> the scan listing that shows the site
	sites map[string]map[uint32]string
}

// addSites takes the sites with a constant number from scan listings.
func (ev *evidence) addSites(found []finding, from []string) {
	for i, f := range found {
		if f.Kind != kindSite || !f.Known {
			continue
		}
		if ev.sites[f.Func] == nil {
			ev.sites[f.Func] = map[uint32]string{}
		}
		if _, dup := ev.sites[f.Func][f.Nr]; !dup {
			ev.sites[f.Func][f.Nr] = from[i]
		}
	}
}

// justified is one line of the listing.
type justified struct {
	Name   string
	Nr     uint32
	Kind   string // "" = no source
	Detail string
}

func cmdJustify(o options, out io.Writer) error {
	l, err := readListsFor(o.dir, o.t)
	if err != nil {
		return err
	}
	ev := evidence{traced: map[string]bool{}, srcDir: o.src, sites: map[string]map[uint32]string{}}
	if len(o.traces) > 0 {
		if ev.traced, err = readTraces(o.traces, l.Sysnum); err != nil {
			return err
		}
	}
	if len(o.sites) > 0 {
		found, from, err := readFindings(o.sites)
		if err != nil {
			return err
		}
		ev.addSites(found, from)
	}
	rows := justifyAll(l, ev)
	var bad []string
	for _, r := range rows {
		kind := r.Kind
		if kind == "" {
			kind = "NONE"
			bad = append(bad, r.Name+": "+r.Detail)
		}
		fmt.Fprintf(out, "%s\t%d\t%s\t%s\n", r.Name, r.Nr, kind, r.Detail)
	}
	if len(bad) > 0 {
		return fmt.Errorf("%d allowed calls without a source (delete them, or name what calls them):\n%s",
			len(bad), strings.Join(bad, "\n"))
	}
	fmt.Fprintf(out, "%d allowed calls, each with a source\n", len(rows))
	return nil
}

// justifyAll lists every allowed name with the first source that holds.
func justifyAll(l lists, ev evidence) []justified {
	reserve := map[string]reserveEntry{}
	for _, e := range l.Reserve {
		reserve[e.Name] = e
	}
	var out []justified
	for _, n := range l.numbered(l.names()) {
		j := justified{Name: n.name, Nr: n.nr}
		e, inReserve := reserve[n.name]
		switch {
		case ev.traced[n.name]:
			j.Kind, j.Detail = "trace", "seen after the first seccomp call"
		case !inReserve:
			j.Detail = "in " + l.T.file(allowFile) + " but in no trace"
		default:
			j.Kind, j.Detail = ev.reserveSource(e, n.nr)
		}
		out = append(out, j)
	}
	return out
}

// reserveSource checks the source column of one reserve line: kind "" and why not, or the
// kind and what was found.
func (ev evidence) reserveSource(e reserveEntry, nr uint32) (kind, detail string) {
	switch e.Group {
	case groupKernel:
		if kernelIssued(e.Name) {
			return groupKernel, "issued by the kernel itself"
		}
		return "", "group kernel, but the kernel does not issue this call itself"
	case groupRuntime:
		if !filepath.IsLocal(filepath.FromSlash(e.Source)) {
			return "", "source " + e.Source + " leaves the src folder"
		}
		names, err := readAsm(filepath.Join(ev.srcDir, filepath.FromSlash(e.Source)))
		if err != nil {
			return "", err.Error()
		}
		if !names[e.Name] {
			return "", e.Source + " defines no SYS_ name for it"
		}
		return groupRuntime, e.Source
	case groupSyscall:
		return ev.syscallSource(e, nr)
	}
	return "", "unknown group " + e.Group
}

func (ev evidence) syscallSource(e reserveEntry, nr uint32) (kind, detail string) {
	file, sym, ok := strings.Cut(e.Source, sourceSep)
	if !ok || sym == "" || !filepath.IsLocal(filepath.FromSlash(file)) {
		return "", "source must be file" + sourceSep + "symbol, got " + e.Source
	}
	text, err := readFile(filepath.Join(ev.srcDir, filepath.FromSlash(file)))
	if err != nil {
		return "", err.Error()
	}
	if !mentionsSys(text, e.Name) {
		return "", file + " does not mention SYS_" + strings.ToUpper(e.Name)
	}
	issued := ev.sites[sym]
	if len(issued) == 0 {
		return "", sym + " issues no system call in any scanned router program (not linked, or not a function that calls the kernel)"
	}
	list, ok := issued[nr]
	if !ok {
		return "", fmt.Sprintf("%s is linked but issues %s, not %s (%d)", sym, numberList(issued), e.Name, nr)
	}
	return groupSyscall, e.Source + " issues it in " + list
}

func numberList(m map[uint32]string) string {
	nrs := make([]string, 0, len(m))
	for nr := range m {
		nrs = append(nrs, strconv.FormatUint(uint64(nr), 10))
	}
	sort.Strings(nrs)
	return strings.Join(nrs, " ")
}

// mentionsSys: the file has the word SYS_<NAME> (not as the start of a longer name).
func mentionsSys(text []byte, name string) bool {
	word := []byte("SYS_" + strings.ToUpper(name))
	for i := bytes.Index(text, word); i >= 0; {
		end := i + len(word)
		if end == len(text) || !isWord(text[end]) {
			return true
		}
		next := bytes.Index(text[end:], word)
		if next < 0 {
			return false
		}
		i = end + next
	}
	return false
}
