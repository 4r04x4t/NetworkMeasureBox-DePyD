package main

// ipktool memsize -in ELF -max-writable BYTES -max-load BYTES -max-sum BYTES (package RT-1043b2a,
// router:mem): the memory the kernel must map to start a program, read from the LOAD lines of
// its program header. A file size says nothing about it: a zero-filled array costs no byte of
// the file and the whole of its size as memory (MemSiz above FileSiz). The nmbd of RT-1043b2
// was 4.3 MB as a file and had a writable segment of 33 MB, which the 32 MiB router refused to
// map (docs/briefs/RT-1043b2a-notes.md).

import (
	"debug/elf"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"path/filepath"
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
	in := fset.String("in", "", "")
	var b MemBudget
	fset.Uint64Var(&b.Writable, "max-writable", 0, "")
	fset.Uint64Var(&b.Load, "max-load", 0, "")
	fset.Uint64Var(&b.Sum, "max-sum", 0, "")
	if err := parse(fset, args, in); err != nil || b.Writable == 0 || b.Load == 0 || b.Sum == 0 {
		return fmt.Errorf("%w: memsize needs -in ELF -max-writable BYTES -max-load BYTES -max-sum BYTES", errUsage)
	}
	f, err := elf.Open(filepath.Clean(*in))
	if err != nil {
		return err
	}
	defer f.Close()
	segs := LoadSegments(f.Progs)
	for i, s := range segs {
		kind := "read-only"
		if s.Writable {
			kind = "writable"
		}
		fmt.Fprintf(stdout, "load\t%d\t%s\tfilesiz\t%d\tmemsiz\t%d\n", i, kind, s.FileSiz, s.MemSiz)
	}
	fmt.Fprintf(stdout, "load\tsum\tmemsiz\t%d\tbudget\twritable %d, any %d, sum %d\n", SumMem(segs), b.Writable, b.Load, b.Sum)
	return b.Check(segs)
}
