package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
)

// justify (verifier finding M1): every allowed call needs a source that can be checked, not
// only a sentence. The sources, in the order they are tried:
//
//	trace    the call was seen in a trace after the first seccomp call
//	runtime  the toolchain file named in reserve defines its SYS_ name
//	syscall  the toolchain file named in reserve mentions its SYS_ name, and the function
//	         named after '#' is in the symbol list of a program built for the router
//	         (go tool nm of a build without inlining: the linker keeps what is reachable)
//	kernel   the kernel issues the call itself (the fixed set kernelIssued)
//
// An entry with none of them is an error: nothing calls it, so it only widens the filter.

// kernelIssued: restart_syscall is put into the registers by the kernel's signal return path
// (kernel/signal.c, arch/mips/kernel/signal.c); no user-mode call site exists for it.
func kernelIssued(name string) bool { return name == "restart_syscall" }

const (
	sourceSep = "#"
	nmFields  = 3
)

// evidence is what justify can look at.
type evidence struct {
	traced map[string]bool
	srcDir string            // GOROOT/src
	syms   map[string]string // linker symbol -> the list that has it
}

// justified is one line of the listing.
type justified struct {
	Name   string
	Nr     uint32
	Kind   string // "" = no source
	Detail string
}

func cmdJustify(o options, out io.Writer) error {
	l, err := readLists(o.dir)
	if err != nil {
		return err
	}
	ev := evidence{traced: map[string]bool{}, srcDir: o.src, syms: map[string]string{}}
	if len(o.traces) > 0 {
		if ev.traced, err = readTraces(o.traces, l.Sysnum); err != nil {
			return err
		}
	}
	for _, p := range o.syms {
		if err := readSyms(p, ev.syms); err != nil {
			return err
		}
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
			j.Detail = "in " + allowFile + " but in no trace"
		default:
			j.Kind, j.Detail = ev.reserveSource(e)
		}
		out = append(out, j)
	}
	return out
}

// reserveSource checks the source column of one reserve line: kind "" and why not, or the
// kind and what was found.
func (ev evidence) reserveSource(e reserveEntry) (kind, detail string) {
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
		return ev.syscallSource(e)
	}
	return "", "unknown group " + e.Group
}

func (ev evidence) syscallSource(e reserveEntry) (kind, detail string) {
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
	list, linked := ev.syms[sym]
	if !linked {
		return "", sym + " is in no symbol list: no router program links it"
	}
	return groupSyscall, e.Source + " linked in " + list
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

// readSyms reads the output of go tool nm ("address type name") into syms. An undefined
// symbol ("U name", no address) is not in the program and is left out.
func readSyms(path string, syms map[string]string) error {
	f, err := openFile(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	n := 0
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) != nmFields {
			continue
		}
		name := fields[nmFields-1]
		if _, dup := syms[name]; !dup {
			syms[name] = filepath.Base(path)
		}
		n++
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if n == 0 {
		return errors.New(path + ": no symbols (a stripped build cannot justify anything)")
	}
	return nil
}
