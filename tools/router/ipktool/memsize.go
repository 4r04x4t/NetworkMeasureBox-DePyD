package main

// ipktool memsize -in ELF | -ipk PACKAGE [-max-writable BYTES] [-max-load BYTES] [-max-sum BYTES]
// (package RT-1043b2a, router:mem and the image recipe): the memory the kernel must map to
// start a program, read from the LOAD lines of its program header. A file size says nothing
// about it: a zero-filled array costs no byte of the file and the whole of its size as memory
// (MemSiz above FileSiz). The nmbd of RT-1043b2 was 4.3 MB as a file and had a writable
// segment of 33 MB, which the 32 MiB router refused to map (docs/briefs/RT-1043b2a-notes.md).
// With -ipk the program is usr/sbin/nmbd of the package's data archive: the image recipe asks
// about the very package it builds from, so a package made before this rule cannot pass.

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"debug/elf"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
)

// The router's budget, the default of the three flags and the only place it is written
// (tools/router/memory.sh and tools/router/imagebuilder.sh both ask without flags). What
// bounds it: the TL-WR1043ND v1 has 24.9 MB for Linux and about 8 MB free when idle; with
// vm.overcommit_memory=0 the kernel refuses a mapping it cannot back, and the writable
// segment is memory that is never given back to the page cache.
//
//	writable  measured 2026-11-21, go1.27.4, linux/mips softfloat, -tags router: 204,080 B
//	          (68,928 B of it in the file; the rest is the runtime's own zero-filled state; a
//	          program that only prints a line has 169,908 B). Budget: that plus 10 %, rounded
//	          up to 64 KiB, as router:size does it. It is 1 % of the board's RAM and 1/128 of
//	          the array that caused the fault, so a new table of 60 KiB already fails.
//	load      no segment above the stripped file budget of router:size (4,784,128 B): a
//	          read-only segment is file content, so above it something is zero-filled.
//	sum       the two together: every file byte mapped and the writable budget on top.
//
// Raise one only with a new measurement and its reason here.
const (
	routerMaxWritable = 262144
	routerMaxLoad     = 4784128
	routerMaxSum      = 5046272
	// maxPackageBytes bounds what is read of a package and of the program in it.
	maxPackageBytes = 64 << 20
	ipkDataName     = "data.tar.gz"
)

// LoadSegment is one PT_LOAD line.
type LoadSegment struct {
	FileSiz, MemSiz uint64
	Writable        bool
}

// MemBudget is the rule: no writable segment above Writable, no segment above Load, and all of
// them together at most Sum.
type MemBudget struct {
	Writable, Load, Sum uint64
}

// LoadSegments takes the PT_LOAD lines of a program header table.
func LoadSegments(progs []*elf.Prog) []LoadSegment {
	var out []LoadSegment
	for _, p := range progs {
		if p.Type != elf.PT_LOAD {
			continue
		}
		out = append(out, LoadSegment{FileSiz: p.Filesz, MemSiz: p.Memsz, Writable: p.Flags&elf.PF_W != 0})
	}
	return out
}

// SumMem is the memory of all segments; a sum that does not fit 64 bits is the largest value,
// which no budget allows.
func SumMem(segs []LoadSegment) uint64 {
	var sum uint64
	for _, s := range segs {
		if s.MemSiz > math.MaxUint64-sum {
			return math.MaxUint64
		}
		sum += s.MemSiz
	}
	return sum
}

// Check applies the budget; a program without a LOAD line is refused (nothing was measured).
func (b MemBudget) Check(segs []LoadSegment) error {
	if len(segs) == 0 {
		return errors.New("no LOAD segment: not a program the kernel can start")
	}
	for i, s := range segs {
		switch {
		case s.Writable && s.MemSiz > b.Writable:
			return fmt.Errorf("LOAD segment %d (writable) needs %d bytes of memory, over the budget %d", i, s.MemSiz, b.Writable)
		case s.MemSiz > b.Load:
			return fmt.Errorf("LOAD segment %d needs %d bytes of memory, over the budget %d", i, s.MemSiz, b.Load)
		}
	}
	if sum := SumMem(segs); sum > b.Sum {
		return fmt.Errorf("the LOAD segments need %d bytes of memory together, over the budget %d", sum, b.Sum)
	}
	return nil
}

func cmdMemSize(args []string, stdout io.Writer) error {
	fset := flag.NewFlagSet("memsize", flag.ContinueOnError)
	in, ipk := fset.String("in", "", ""), fset.String("ipk", "", "")
	b := MemBudget{Writable: routerMaxWritable, Load: routerMaxLoad, Sum: routerMaxSum}
	fset.Uint64Var(&b.Writable, "max-writable", b.Writable, "")
	fset.Uint64Var(&b.Load, "max-load", b.Load, "")
	fset.Uint64Var(&b.Sum, "max-sum", b.Sum, "")
	if err := parse(fset, args); err != nil || (*in == "") == (*ipk == "") || b.Writable == 0 || b.Load == 0 || b.Sum == 0 {
		return fmt.Errorf("%w: memsize needs -in ELF or -ipk PACKAGE, and budgets above 0 [-max-writable -max-load -max-sum]", errUsage)
	}
	prog, err := memProgram(*in, *ipk)
	if err != nil {
		return err
	}
	f, err := elf.NewFile(bytes.NewReader(prog))
	if err != nil {
		return err
	}
	segs := LoadSegments(f.Progs)
	for i, s := range segs {
		kind := "read-only"
		if s.Writable {
			kind = "writable"
		}
		fmt.Fprintf(stdout, "load\t%d\t%s\tfilesiz\t%d\tmemsiz\t%d\n", i, kind, s.FileSiz, s.MemSiz)
	}
	fmt.Fprintf(stdout, "load\tsum\tmemsiz\t%d\n", SumMem(segs))
	fmt.Fprintf(stdout, "budget\twritable\t%d\tload\t%d\tsum\t%d\n", b.Writable, b.Load, b.Sum)
	return b.Check(segs)
}

// memProgram reads the program: the file in, or usr/sbin/nmbd of the package ipk.
func memProgram(in, ipk string) ([]byte, error) {
	if in != "" {
		return readBounded(in)
	}
	pkg, err := readBounded(ipk)
	if err != nil {
		return nil, err
	}
	return ProgramOfIpk(pkg)
}

// readBounded reads a regular file of at most maxPackageBytes.
func readBounded(path string) ([]byte, error) {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readCapped(f, filepath.Base(path))
}

// readCapped reads all of r, at most maxPackageBytes; more is an error, not a cut.
func readCapped(r io.Reader, what string) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxPackageBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	if len(b) > maxPackageBytes {
		return nil, fmt.Errorf("%s is longer than %d bytes", what, maxPackageBytes)
	}
	return b, nil
}

// ProgramOfIpk takes usr/sbin/nmbd out of a package as Build makes it (an outer tar.gz with
// data.tar.gz in it). The program must be there exactly once and be a regular file.
func ProgramOfIpk(pkg []byte) ([]byte, error) {
	data, err := tarGzEntry(pkg, ipkDataName, "./"+ipkDataName)
	if err != nil {
		return nil, fmt.Errorf("package: %w", err)
	}
	prog, err := tarGzEntry(data, "."+binPath, binPath[1:])
	if err != nil {
		return nil, fmt.Errorf("%s: %w", ipkDataName, err)
	}
	return prog, nil
}

// tarGzEntry is the content of the one regular file of a tar.gz that has one of the names.
func tarGzEntry(archive []byte, names ...string) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, err
	}
	var found []byte
	tr := tar.NewReader(zr)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if !isName(h.Name, names) {
			continue
		}
		if h.Typeflag != tar.TypeReg || found != nil {
			return nil, fmt.Errorf("%s is there twice or is not a regular file", names[0])
		}
		if found, err = readCapped(tr, names[0]); err != nil {
			return nil, err
		}
	}
	if found == nil {
		return nil, fmt.Errorf("no %s", names[0])
	}
	return found, nil
}

func isName(name string, names []string) bool {
	for _, n := range names {
		if name == n {
			return true
		}
	}
	return false
}
