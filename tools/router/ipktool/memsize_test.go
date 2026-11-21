package main

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The budget of the test cases: a quarter MiB writable, 4 MiB a segment, 5 MiB together.
var testBudget = MemBudget{Writable: 256 << 10, Load: 4 << 20, Sum: 5 << 20}

// The three LOAD lines of the nmbd that did not start on the router (RT-1043b2 at 595a17f,
// go1.27.4, readelf -lW): the writable one is 79,776 bytes in the file and 33.7 MB as memory.
var faultSegments = []LoadSegment{
	{FileSiz: 0x231840, MemSiz: 0x231840},
	{FileSiz: 0x1b4340, MemSiz: 0x1b4340},
	{FileSiz: 0x137a0, MemSiz: 0x2034a50, Writable: true},
}

// RT-1043b2a: the rule refuses the program of the device fault and names the writable segment;
// it passes the same program with the array gone, and each limit refuses on its own.
func TestMemBudgetCheck(t *testing.T) {
	fixed := append([]LoadSegment{}, faultSegments...)
	fixed[2].MemSiz = 0x31d30
	cases := []struct {
		name string
		segs []LoadSegment
		want string // part of the error, "" for none
	}{
		{"the device fault", faultSegments, "LOAD segment 2 (writable) needs 33770064 bytes"},
		{"fixed", fixed, ""},
		{"exactly the writable budget", []LoadSegment{{MemSiz: 256 << 10, Writable: true}}, ""},
		{"one byte over the writable budget", []LoadSegment{{MemSiz: 256<<10 + 1, Writable: true}}, "(writable)"},
		{"read-only above the writable budget", []LoadSegment{{MemSiz: 4 << 20}}, ""},
		{"one byte over the segment budget", []LoadSegment{{MemSiz: 4<<20 + 1}}, "LOAD segment 0 needs"},
		{"each fits, the sum does not", []LoadSegment{{MemSiz: 3 << 20}, {MemSiz: 2 << 20}, {MemSiz: 1, Writable: true}}, "together"},
		{"a sum beyond 64 bits", []LoadSegment{{MemSiz: math.MaxUint64}, {MemSiz: 2}}, "needs"},
		{"no segment", nil, "no LOAD segment"},
	}
	for _, c := range cases {
		err := testBudget.Check(c.segs)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: got %v, want an error with %q", c.name, err, c.want)
		}
	}
	if got := SumMem([]LoadSegment{{MemSiz: math.MaxUint64 - 1}, {MemSiz: 2}}); got != math.MaxUint64 {
		t.Errorf("overflowing sum %d, want the largest value", got)
	}
}

// elfFile is a big-endian 32-bit MIPS program header table as the router build has it: the
// given segments as PT_LOAD lines and one PT_GNU_STACK line, which is not memory of the file.
func elfFile(t *testing.T, segs []LoadSegment) string {
	t.Helper()
	const ehSize, phSize = 52, 32
	phnum := uint16(len(segs) + 1) // #nosec G115 -- the test's three segments and the stack line
	h := elf.Header32{Type: uint16(elf.ET_EXEC), Machine: uint16(elf.EM_MIPS), Version: 1, Phoff: ehSize,
		Ehsize: ehSize, Phentsize: phSize, Phnum: phnum}
	copy(h.Ident[:], []byte{0x7f, 'E', 'L', 'F', byte(elf.ELFCLASS32), byte(elf.ELFDATA2MSB), byte(elf.EV_CURRENT)})
	var b bytes.Buffer
	if err := binary.Write(&b, binary.BigEndian, h); err != nil {
		t.Fatal(err)
	}
	progs := []elf.Prog32{}
	for _, s := range segs {
		if s.FileSiz > math.MaxUint32 || s.MemSiz > math.MaxUint32 {
			t.Fatalf("segment %+v does not fit a 32-bit program header", s)
		}
		p := elf.Prog32{Type: uint32(elf.PT_LOAD), Flags: uint32(elf.PF_R)}
		p.Filesz = uint32(s.FileSiz) // #nosec G115 -- checked above
		p.Memsz = uint32(s.MemSiz)   // #nosec G115 -- checked above
		if s.Writable {
			p.Flags |= uint32(elf.PF_W)
		}
		progs = append(progs, p)
	}
	progs = append(progs, elf.Prog32{Type: uint32(elf.PT_GNU_STACK), Memsz: 0x7fffffff, Flags: uint32(elf.PF_R | elf.PF_W)})
	if err := binary.Write(&b, binary.BigEndian, progs); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(t.TempDir(), "prog")
	if err := os.WriteFile(name, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return name
}

// The command reads the LOAD lines of a file (and only those), prints each with the sum, and
// its exit code is the rule's.
func TestMemSizeCLI(t *testing.T) {
	budget := []string{"-max-writable", "262144", "-max-load", "4194304", "-max-sum", "5242880"}
	var out, errb strings.Builder
	fault := elfFile(t, faultSegments)
	if rc := run(append([]string{"memsize", "-in", fault}, budget...), &out, &errb); rc != exitFail {
		t.Fatalf("the device fault: rc %d, out %q err %q", rc, out.String(), errb.String())
	}
	for _, want := range []string{"load\t2\twritable\tfilesiz\t79776\tmemsiz\t33770064\n", "load\tsum\tmemsiz\t37856720\t"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output %q lacks %q", out.String(), want)
		}
	}
	if strings.Count(out.String(), "\n") != 4 {
		t.Errorf("output %q: want three LOAD lines and the sum (the stack line is not a LOAD line)", out.String())
	}
	if !strings.Contains(errb.String(), "LOAD segment 2 (writable)") {
		t.Errorf("error %q does not name the segment", errb.String())
	}
	fixed := append([]LoadSegment{}, faultSegments...)
	fixed[2].MemSiz = 0x31d30
	out.Reset()
	if rc := run(append([]string{"memsize", "-in", elfFile(t, fixed)}, budget...), &out, &errb); rc != exitOK {
		t.Fatalf("fixed: rc %d, out %q err %q", rc, out.String(), errb.String())
	}
	// A budget that is not given is a usage error, never "no limit"; a file that is no ELF fails.
	for _, args := range [][]string{{"memsize", "-in", fault}, {"memsize", "-in", fault, "-max-writable", "1", "-max-load", "1"},
		append([]string{"memsize"}, budget...), {"memsize", "-in", fault, "-max-writable", "0", "-max-load", "1", "-max-sum", "1"}} {
		if rc := run(args, &out, &errb); rc != exitUsage {
			t.Errorf("%v: rc %d, want usage", args, rc)
		}
	}
	text := filepath.Join(t.TempDir(), "text")
	if err := os.WriteFile(text, []byte("#!/bin/sh\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if rc := run(append([]string{"memsize", "-in", text}, budget...), &out, &errb); rc != exitFail {
		t.Errorf("not an ELF file: rc %d, want a failure", rc)
	}
}
