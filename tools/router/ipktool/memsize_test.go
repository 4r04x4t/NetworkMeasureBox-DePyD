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
	"time"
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

// The command reads the LOAD lines of a file (and only those), prints each with the sum and
// the budget, and its exit code is the rule's.
func TestMemSizeCLI(t *testing.T) {
	budget := []string{"-max-writable", "262144", "-max-load", "4194304", "-max-sum", "5242880"}
	var out, errb strings.Builder
	fault := elfFile(t, faultSegments)
	if rc := run(append([]string{"memsize", "-in", fault}, budget...), &out, &errb); rc != exitFail {
		t.Fatalf("the device fault: rc %d, out %q err %q", rc, out.String(), errb.String())
	}
	for _, want := range []string{"load\t2\twritable\tfilesiz\t79776\tmemsiz\t33770064\n", "load\tsum\tmemsiz\t37856720\n",
		"budget\twritable\t262144\tload\t4194304\tsum\t5242880\n"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output %q lacks %q", out.String(), want)
		}
	}
	if strings.Count(out.String(), "\n") != 5 {
		t.Errorf("output %q: want three LOAD lines, the sum and the budget (the stack line is not a LOAD line)", out.String())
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
	text := filepath.Join(t.TempDir(), "text")
	if err := os.WriteFile(text, []byte("#!/bin/sh\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if rc := run(append([]string{"memsize", "-in", text}, budget...), &out, &errb); rc != exitFail {
		t.Errorf("not an ELF file: rc %d, want a failure", rc)
	}
}

// Without budget flags the rule is the router's budget (never "no limit"): the device fault
// is refused and the output names the three figures. A budget of 0, no input, or both inputs
// are usage errors.
func TestMemSizeDefaultsAndUsage(t *testing.T) {
	var out, errb strings.Builder
	fault := elfFile(t, faultSegments)
	if rc := run([]string{"memsize", "-in", fault}, &out, &errb); rc != exitFail {
		t.Fatalf("the device fault without flags: rc %d, out %q err %q", rc, out.String(), errb.String())
	}
	if want := "budget\twritable\t262144\tload\t4784128\tsum\t5046272\n"; !strings.Contains(out.String(), want) {
		t.Errorf("output %q lacks the router budget %q", out.String(), want)
	}
	// One byte over the router's writable budget, alone.
	over := elfFile(t, []LoadSegment{{MemSiz: routerMaxWritable + 1, Writable: true}})
	at := elfFile(t, []LoadSegment{{MemSiz: routerMaxWritable, Writable: true}})
	if rc := run([]string{"memsize", "-in", over}, &out, &errb); rc != exitFail {
		t.Errorf("one byte over the router budget: rc %d", rc)
	}
	if rc := run([]string{"memsize", "-in", at}, &out, &errb); rc != exitOK {
		t.Errorf("exactly the router budget: rc %d, err %q", rc, errb.String())
	}
	for _, args := range [][]string{{"memsize"}, {"memsize", "-in", fault, "-ipk", fault}, {"memsize", "-in", fault, "-max-writable", "0"},
		{"memsize", "-in", fault, "-max-load", "0"}, {"memsize", "-in", fault, "-max-sum", "0"}, {"memsize", "-in", fault, "extra"}} {
		if rc := run(args, &out, &errb); rc != exitUsage {
			t.Errorf("%v: rc %d, want usage", args, rc)
		}
	}
}

// ipkWith builds a package as "ipktool build" does, with the given program as usr/sbin/nmbd.
func ipkWith(t *testing.T, prog string) string {
	t.Helper()
	body, err := os.ReadFile(prog) // #nosec G304 -- the test's own throwaway file
	if err != nil {
		t.Fatal(err)
	}
	data := []File{{Path: "/etc/init.d/nmbd", Mode: 0o755, Body: []byte("#!/bin/sh\n")}, {Path: binPath, Mode: 0o755, Body: body}}
	p, err := Build(testMeta, data, nil, time.Unix(1, 0))
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(t.TempDir(), p.FileName())
	if err := os.WriteFile(name, p.Bytes, 0o600); err != nil {
		t.Fatal(err)
	}
	return name
}

// The image recipe's question (independent check of RT-1043b2a): -ipk applies the rule to
// usr/sbin/nmbd of the package itself. A package with the program of the device fault is
// refused for its writable segment, the same package with the fixed program passes, and a
// package without the program, with two of them, or one that is no package fails: no
// program, no proof.
func TestMemSizeOfPackage(t *testing.T) {
	var out, errb strings.Builder
	if rc := run([]string{"memsize", "-ipk", ipkWith(t, elfFile(t, faultSegments))}, &out, &errb); rc != exitFail ||
		!strings.Contains(errb.String(), "LOAD segment 2 (writable) needs 33770064 bytes") {
		t.Fatalf("package with the device fault: rc %d, err %q", rc, errb.String())
	}
	fixed := append([]LoadSegment{}, faultSegments...)
	fixed[2].MemSiz = 0x31d30
	out.Reset()
	if rc := run([]string{"memsize", "-ipk", ipkWith(t, elfFile(t, fixed))}, &out, &errb); rc != exitOK ||
		!strings.Contains(out.String(), "load\t2\twritable\tfilesiz\t79776\tmemsiz\t204080\n") {
		t.Fatalf("package with the fixed program: rc %d, out %q err %q", rc, out.String(), errb.String())
	}
	prog, err := os.ReadFile(elfFile(t, fixed)) // #nosec G304 -- the test's own throwaway file
	if err != nil {
		t.Fatal(err)
	}
	inner := func(files ...File) []byte {
		data, err := tarGz(files, time.Unix(1, 0), true)
		if err != nil {
			t.Fatal(err)
		}
		outer, err := tarGz([]File{{Path: "data.tar.gz", Mode: 0o644, Body: data}}, time.Unix(1, 0), false)
		if err != nil {
			t.Fatal(err)
		}
		return outer
	}
	nmbd := File{Path: binPath, Mode: 0o755, Body: prog}
	if got, err := ProgramOfIpk(inner(nmbd)); err != nil || !bytes.Equal(got, prog) {
		t.Fatalf("the hand-made package: %v", err)
	}
	for name, pkg := range map[string][]byte{
		"no program":        inner(File{Path: "/usr/sbin/other", Mode: 0o755, Body: prog}),
		"the program twice": inner(nmbd, nmbd),
		"no data archive":   mustTarGz(t, File{Path: "debian-binary", Mode: 0o644, Body: []byte("2.0\n")}),
		"not a package":     []byte("package body\n"),
		"empty":             nil,
	} {
		if _, err := ProgramOfIpk(pkg); err == nil {
			t.Errorf("%s: a program was found", name)
		}
	}
}

func mustTarGz(t *testing.T, files ...File) []byte {
	t.Helper()
	b, err := tarGz(files, time.Unix(1, 0), false)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
