// Command seccompgen writes and checks nmbd's seccomp allow list for linux/mips (package
// RT-1043a3-2, brief RT-1043a3 5.3). Standard library only.
//
//	seccompgen gen     -dir internal/sandbox
//	seccompgen check   -dir internal/sandbox [-trace FILE]...   (router:seccomp-drift)
//	seccompgen runtime -dir internal/sandbox -asm GOROOT/src/runtime/sys_linux_mipsx.s \
//	                   -asm GOROOT/src/internal/runtime/syscall/linux/defs_linux_mipsx.go
//
// check fails when the generated file is not what gen writes, when a name has no number, and,
// given traces of qemu-mips-static -strace, when a traced call is in neither allow nor reserve
// (it would be denied) or an allow name was not traced (stale). runtime (router:seccomp-runtime)
// fails when the runtime group of reserve differs from the SYS_ names of the toolchain's files
// (names the image kernel's table does not have are reported and left out: they can only fail).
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

func run(args []string, stdout, stderr io.Writer) int {
	cmds := map[string]func(dir string, traces, asm []string, out io.Writer) error{
		"gen": cmdGen, "check": cmdCheck, "runtime": cmdRuntime,
	}
	if len(args) == 0 || cmds[args[0]] == nil {
		fmt.Fprintln(stderr, "usage: seccompgen gen|check|runtime -dir DIR [-trace FILE]... [-asm FILE]")
		return exitUsage
	}
	fs := flag.NewFlagSet("seccompgen "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", "", "the internal/sandbox folder")
	var traces, asm multiFlag
	fs.Var(&traces, "trace", "a qemu-mips-static -strace log (check; repeatable)")
	fs.Var(&asm, "asm", "a runtime source file of the toolchain (runtime; repeatable)")
	if err := fs.Parse(args[1:]); err != nil || *dir == "" || fs.NArg() > 0 || (args[0] == "runtime" && len(asm) == 0) {
		fmt.Fprintln(stderr, "seccompgen: bad arguments")
		return exitUsage
	}
	if err := cmds[args[0]](*dir, traces, asm, stdout); err != nil {
		fmt.Fprintf(stderr, "seccompgen %s: %v\n", args[0], err)
		return exitFail
	}
	return exitOK
}

func cmdGen(dir string, _, _ []string, out io.Writer) error {
	l, err := readLists(dir)
	if err != nil {
		return err
	}
	if err := writeFile(filepath.Join(dir, genFile), generate(l)); err != nil {
		return err
	}
	fmt.Fprintf(out, "%s: %d names (%d allow, %d reserve)\n", genFile, len(l.names()), len(l.Allow), len(l.Reserve))
	return nil
}

func cmdCheck(dir string, traces, _ []string, out io.Writer) error {
	l, err := readLists(dir)
	if err != nil {
		return err
	}
	have, err := readFile(filepath.Join(dir, genFile))
	if err != nil {
		return err
	}
	var problems []string
	if !bytes.Equal(have, generate(l)) {
		problems = append(problems, genFile+" is not what seccompgen gen writes (hand edit, or gen not run)")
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
			p = append(p, "traced call "+n+" is in neither "+allowFile+" nor "+reserveFile+" (it would be denied)")
		}
	}
	for _, n := range l.Allow {
		if !traced[n] {
			p = append(p, "stale "+allowFile+" entry "+n+": not traced (move it to "+reserveFile+" with a reason or delete it)")
		}
	}
	return p
}

func cmdRuntime(dir string, _, asm []string, out io.Writer) error {
	l, err := readLists(dir)
	if err != nil {
		return err
	}
	sys := map[string]bool{}
	for _, p := range asm {
		names, err := readAsm(p)
		if err != nil {
			return err
		}
		if len(names) == 0 {
			return fmt.Errorf("%s defines no SYS_ name", p)
		}
		for n := range names {
			if _, ok := l.Sysnum[n]; !ok {
				fmt.Fprintf(out, "runtime name %s is not in %s (the image kernel lacks it; the call can only fail): left out\n", n, sysnumFile)
				continue
			}
			sys[n] = true
		}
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
	return asmNames(f)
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
			p = append(p, "runtime calls "+n+" but the runtime group of "+reserveFile+" lacks it")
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
