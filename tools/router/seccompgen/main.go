// Command seccompgen writes and checks nmbd's seccomp allow list for linux/mips (package
// RT-1043a3-2, brief RT-1043a3 5.3) and, with -arch amd64, arm64 or arm, the lists of the
// general build (package P-10a-1, brief P-10a B1; gen, check, runtime and justify only: the
// scan of linked programs reads mips code). Standard library only.
//
//	seccompgen gen     -dir internal/sandbox
//	seccompgen check   -dir internal/sandbox [-trace FILE]...   (router:seccomp-drift)
//	seccompgen runtime -dir internal/sandbox -asm GOROOT/src/runtime/sys_linux_mipsx.s \
//	                   -asm GOROOT/src/internal/runtime/syscall/linux/defs_linux_mipsx.go
//	seccompgen justify -dir internal/sandbox -src GOROOT/src [-trace FILE]... [-sites FILE]...
//	seccompgen scan    -bin PROGRAM [-funcs pclntab|symtab]     (scan.go, mips.go)
//	seccompgen linked  -dir internal/sandbox -sites FILE...     (linked.go)
//
// check fails when the generated file is not what gen writes, when a name has no number, and,
// given traces of qemu-mips-static -strace, when a traced call is in neither allow nor reserve
// (it would be denied) or an allow name was not traced (stale). runtime (router:seccomp-runtime)
// fails when the runtime group of reserve differs from the SYS_ names of the toolchain's files
// (names the image kernel's table does not have are reported and left out: they can only fail).
// justify lists every allowed call with the source that justifies it and fails on one with none
// (justify.go). scan lists every system call site of a linked linux/mips program with its
// number; linked fails on a linked number the filter refuses that is not reviewed in
// linked_refused_linux_mips.txt, and on a site whose number is not a constant.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	exitOK    = 0
	exitFail  = 1
	exitUsage = 2
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

// options is the command line after the command word.
type options struct {
	dir, src, funcs          string
	traces, asm, sites, bins multiFlag
	// t is the architecture of -arch; the zero value is the router's mips.
	t target
}

func run(args []string, stdout, stderr io.Writer) int {
	cmds := map[string]func(o options, out io.Writer) error{
		"gen": cmdGen, "check": cmdCheck, "runtime": cmdRuntime, "justify": cmdJustify,
		"scan": cmdScan, "linked": cmdLinked,
	}
	if len(args) == 0 || cmds[args[0]] == nil {
		fmt.Fprintln(stderr, "usage: seccompgen gen|check|runtime|justify|linked -dir DIR [-trace FILE]... [-asm FILE]... [-src DIR] [-sites FILE]... | seccompgen scan -bin FILE")
		return exitUsage
	}
	fs := flag.NewFlagSet("seccompgen "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	var o options
	arch := fs.String("arch", archMips, "the architecture of the lists: mips, amd64, arm64 or arm")
	fs.StringVar(&o.dir, "dir", "", "the internal/sandbox folder")
	fs.StringVar(&o.src, "src", "", "the toolchain's src folder (justify)")
	fs.Var(&o.traces, "trace", "a qemu-mips-static -strace log (check, justify; repeatable)")
	fs.Var(&o.asm, "asm", "a runtime source file of the toolchain (runtime; repeatable)")
	fs.Var(&o.sites, "sites", "a seccompgen scan listing of a router program (justify: built without inlining; linked; repeatable)")
	fs.Var(&o.bins, "bin", "a linux/mips program (scan)")
	fs.StringVar(&o.funcs, "funcs", "", "where scan takes the function list from: pclntab or symtab (default: pclntab if the program has one)")
	parsed := fs.Parse(args[1:]) == nil
	t, known := targetOf(*arch)
	o.t = t
	if !parsed || !known || fs.NArg() > 0 || badOptions(args[0], o) {
		fmt.Fprintln(stderr, "seccompgen: bad arguments")
		return exitUsage
	}
	if err := cmds[args[0]](o, stdout); err != nil {
		fmt.Fprintf(stderr, "seccompgen %s: %v\n", args[0], err)
		return exitFail
	}
	return exitOK
}

// badOptions: what each command cannot run without.
func badOptions(cmd string, o options) bool {
	switch cmd {
	case "scan":
		return len(o.bins) != 1 || o.dir != "" || !o.t.router()
	case "runtime":
		return o.dir == "" || len(o.asm) == 0
	case "justify":
		return o.dir == "" || o.src == ""
	case "linked":
		return o.dir == "" || len(o.sites) == 0 || !o.t.router()
	}
	return o.dir == ""
}

func cmdGen(o options, out io.Writer) error {
	dir, gen := o.dir, o.t.file(genFile)
	l, err := readListsFor(dir, o.t)
	if err != nil {
		return err
	}
	if err := writeFile(filepath.Join(dir, gen), generate(l)); err != nil {
		return err
	}
	fmt.Fprintf(out, "%s: %d names (%d allow, %d reserve)\n", gen, len(l.names()), len(l.Allow), len(l.Reserve))
	return nil
}

func cmdCheck(o options, out io.Writer) error {
	dir, traces, gen := o.dir, o.traces, o.t.file(genFile)
	l, err := readListsFor(dir, o.t)
	if err != nil {
		return err
	}
	have, err := readFile(filepath.Join(dir, gen))
	if err != nil {
		return err
	}
	var problems []string
	if !bytes.Equal(have, generate(l)) {
		problems = append(problems, gen+" is not what seccompgen gen writes (hand edit, or gen not run)")
	}
	if len(traces) > 0 {
		traced, err := readTraces(traces, l.Sysnum)
		if err != nil {
			return err
		}
		problems = append(problems, drift(l, traced)...)
		fmt.Fprintf(out, "traced after seccomp: %s\n", strings.Join(sortedKeys(traced), " "))
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "\n"))
	}
	fmt.Fprintf(out, "allow %d, reserve %d, traces %d: no drift\n", len(l.Allow), len(l.Reserve), len(traces))
	return nil
}

func readTraces(paths []string, sysnum map[string]uint32) (map[string]bool, error) {
	all := map[string]bool{}
	for _, p := range paths {
		f, err := openFile(p)
		if err != nil {
			return nil, err
		}
		names, saw, err := traceNames(f, sysnum)
		_ = f.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		if !saw {
			return nil, fmt.Errorf("%s: no seccomp call in the trace (sandbox.Install not reached)", p)
		}
		for n := range names {
			all[n] = true
		}
	}
	return all, nil
}

// drift: allow must equal the traced names minus reserve (A3-R12).
func drift(l lists, traced map[string]bool) []string {
	known := map[string]bool{}
	for _, n := range l.names() {
		known[n] = true
	}
	var p []string
	for _, n := range sortedKeys(traced) {
		if !known[n] {
			p = append(p, "traced call "+n+" is in neither "+l.T.file(allowFile)+" nor "+l.T.file(reserveFile)+" (it would be denied)")
		}
	}
	for _, n := range l.Allow {
		if !traced[n] {
			p = append(p, "stale "+l.T.file(allowFile)+" entry "+n+": not traced (move it to "+l.T.file(reserveFile)+" with a reason or delete it)")
		}
	}
	return p
}

func cmdRuntime(o options, out io.Writer) error {
	asm := o.asm
	l, err := readListsFor(o.dir, o.t)
	if err != nil {
		return err
	}
	sys, defined := map[string]bool{}, map[string]bool{}
	for _, p := range asm {
		names, err := readAsm(p)
		if err != nil {
			return err
		}
		if len(names) == 0 {
			return fmt.Errorf("%s defines no SYS_ name", p)
		}
		for n := range names {
			defined[n] = true
			if _, ok := l.Sysnum[n]; !ok {
				fmt.Fprintf(out, "runtime name %s is not in %s (the image kernel lacks it; the call can only fail): left out\n", n, l.T.file(sysnumFile))
				continue
			}
			sys[n] = true
		}
	}
	if p := dropUnused(l, sys, defined); len(p) > 0 {
		return errors.New(strings.Join(p, "\n"))
	}
	if p := runtimeDiff(l, sys); len(p) > 0 {
		return errors.New(strings.Join(p, "\n"))
	}
	fmt.Fprintf(out, "runtime group equals the %d SYS_ names of %s\n", len(sys), strings.Join(asm, ", "))
	return nil
}

func readAsm(path string) (map[string]bool, error) {
	f, err := openFile(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	names, err := asmNames(f)
	if err != nil {
		return nil, err
	}
	respell(names)
	return names, nil
}

// dropUnused takes the names of the target's unused file out of sys (P-10a-1: names the
// toolchain's file defines for another system, such as Android's log socket, or that the
// runtime issues before main only). A line whose name the toolchain's files do not define is
// stale and is a problem: it would hide nothing today and a real call tomorrow.
func dropUnused(l lists, sys, defined map[string]bool) []string {
	var p []string
	for _, e := range l.Unused {
		if !defined[e.Name] {
			p = append(p, l.T.unusedFile()+" names "+e.Name+", which the toolchain's files do not define: delete the line")
		}
		delete(sys, e.Name)
	}
	return p
}

// runtimeDiff compares the runtime group of reserve with the SYS_ names (A3-R42).
func runtimeDiff(l lists, sys map[string]bool) []string {
	group := map[string]bool{}
	for _, e := range l.Reserve {
		if e.Group == groupRuntime {
			group[e.Name] = true
		}
	}
	var p []string
	for _, n := range sortedKeys(sys) {
		if !group[n] {
			p = append(p, "runtime calls "+n+" but the runtime group of "+l.T.file(reserveFile)+" lacks it")
		}
	}
	for _, n := range sortedKeys(group) {
		if !sys[n] {
			p = append(p, "runtime group names "+n+" which the toolchain's file no longer has")
		}
	}
	return p
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
