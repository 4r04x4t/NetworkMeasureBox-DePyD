package main

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"path/filepath"
	"strings"
	"testing"
)

// testFunc is one function of a test program.
type testFunc struct {
	name  string
	addr  uint32
	words []uint32
}

// testImage is a test program: its functions, words of text outside every function, words
// of a data section, and whether it has a symbol table.
type testImage struct {
	machine  elf.Machine
	funcs    []testFunc
	loose    map[uint32]uint32
	data     []uint32
	dataSec  string // the data section's name; empty is .rodata
	stripped bool
}

const (
	textBase    = 0x1000
	dataBase    = 0x8000
	ehdrSize    = 52
	shdrSize    = 40
	symSize     = 16
	symFunc     = 0x12 // STB_GLOBAL, STT_FUNC
	secText     = 1
	testMachine = elf.EM_MIPS
)

// size is the length of a part of the test image.
func size(b []byte) uint32 { return uint32(len(b)) } // #nosec G115 -- a test image of a few kilobytes

// testText lays the functions and the loose words out as the .text section.
func testText(img testImage) []byte {
	end := uint32(textBase)
	for _, f := range img.funcs {
		end = max(end, f.addr+size(wordBytes(f.words)))
	}
	for addr := range img.loose {
		end = max(end, addr+insnBytes)
	}
	text := make([]byte, end-textBase)
	for _, f := range img.funcs {
		copy(text[f.addr-textBase:], wordBytes(f.words))
	}
	for addr, w := range img.loose {
		binary.BigEndian.PutUint32(text[addr-textBase:], w)
	}
	return text
}

func wordBytes(words []uint32) []byte {
	b := make([]byte, 0, len(words)*insnBytes)
	for _, w := range words {
		b = binary.BigEndian.AppendUint32(b, w)
	}
	return b
}

// testSymbols is the symbol table and its string table: one function symbol per function.
func testSymbols(t *testing.T, funcs []testFunc) (symtab, strtab []byte) {
	t.Helper()
	strtab = []byte{0}
	var b bytes.Buffer
	b.Write(make([]byte, symSize)) // the null symbol
	for _, f := range funcs {
		sym := elf.Sym32{Name: size(strtab), Value: f.addr, Size: size(wordBytes(f.words)), Info: symFunc, Shndx: secText}
		strtab = append(append(strtab, f.name...), 0)
		if err := binary.Write(&b, binary.BigEndian, sym); err != nil {
			t.Fatal(err)
		}
	}
	return b.Bytes(), strtab
}

// testELF writes a 32-bit big-endian ELF file with a .text and a .rodata section and, unless
// stripped, a symbol table: just enough for debug/elf, laid out as header, text, rodata,
// symtab, strtab, shstrtab, section headers.
func testELF(t *testing.T, img testImage) string {
	t.Helper()
	text, rodata := testText(img), wordBytes(img.data)
	symtab, strtab := testSymbols(t, img.funcs)
	dataSec := img.dataSec
	if dataSec == "" {
		dataSec = ".rodata"
	}
	shstr := []byte("\x00.text\x00" + dataSec + "\x00.symtab\x00.strtab\x00.shstrtab\x00")
	name := func(s string) uint32 { return size(shstr[:bytes.Index(shstr, []byte(s+"\x00"))]) }
	body := make([]byte, ehdrSize)
	place := func(b []byte) uint32 { off := size(body); body = append(body, b...); return off }
	secs := []elf.Section32{{}, {Name: name(".text"), Type: uint32(elf.SHT_PROGBITS), Flags: uint32(elf.SHF_ALLOC | elf.SHF_EXECINSTR),
		Addr: textBase, Off: place(text), Size: size(text), Addralign: insnBytes},
		{Name: name(dataSec), Type: uint32(elf.SHT_PROGBITS), Flags: uint32(elf.SHF_ALLOC),
			Addr: dataBase, Off: place(rodata), Size: size(rodata), Addralign: insnBytes}}
	if !img.stripped {
		secs = append(secs,
			elf.Section32{Name: name(".symtab"), Type: uint32(elf.SHT_SYMTAB), Off: place(symtab), Size: size(symtab), Link: 4, Info: 1, Entsize: symSize},
			elf.Section32{Name: name(".strtab"), Type: uint32(elf.SHT_STRTAB), Off: place(strtab), Size: size(strtab)})
	}
	secs = append(secs, elf.Section32{Name: name(".shstrtab"), Type: uint32(elf.SHT_STRTAB), Off: place(shstr), Size: size(shstr)})
	nsec := uint16(len(secs)) // #nosec G115 -- four or six sections
	hdr := elf.Header32{Type: uint16(elf.ET_EXEC), Machine: uint16(img.machine), Version: 1, Entry: textBase, Shoff: size(body),
		Ehsize: ehdrSize, Shentsize: shdrSize, Shnum: nsec, Shstrndx: nsec - 1}
	copy(hdr.Ident[:], []byte{0x7f, 'E', 'L', 'F', byte(elf.ELFCLASS32), byte(elf.ELFDATA2MSB), 1})
	var out bytes.Buffer
	for _, part := range []any{hdr, body[ehdrSize:], secs} {
		if err := binary.Write(&out, binary.BigEndian, part); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(t.TempDir(), "prog")
	if err := writeFile(path, out.Bytes()); err != nil {
		t.Fatal(err)
	}
	return path
}

// The test program: a stub as the toolchain writes it, a stub that hands its argument on,
// and callers of every kind.
const (
	aRaw, aFwd, aClose, aExit, aLost, aTwo = 0x1000, 0x1100, 0x1200, 0x1300, 0x1400, 0x1500
	frame                                  = 24
)

func framed(body ...uint32) []uint32 {
	w := []uint32{sw(regRA, neg(frame), regSP), addiu(regSP, regSP, neg(frame)), sw(regRA, 0, regSP)}
	w = append(w, body...)
	return append(w, lw(regRA, 0, regSP), addiu(regSP, regSP, frame), wJrRA, wNop)
}

func testProgram() []testFunc {
	return []testFunc{
		{"pkg.raw", aRaw, []uint32{lw(rA0, 8, regSP), lw(regV0, 4, regSP), wSyscall, wJrRA, wNop}},
		{"pkg.fwd", aFwd, framed(lw(rAT, frame+4, regSP), sw(rAT, 4, regSP), lw(rAT, frame+8, regSP), sw(rAT, 8, regSP), jal(aRaw), wNop)},
		{"pkg.Close", aClose, framed(li(rAT, 4006), sw(rAT, 4, regSP), jal(aFwd), wNop)},
		{"pkg.exit", aExit, []uint32{lw(rA0, 4, regSP), li(regV0, 4246), wSyscall}},
		{"pkg.two", aTwo, framed(li(rAT, 4003), sw(rAT, 4, regSP), jal(aRaw), wNop, li(rAT, 4004), sw(rAT, 4, regSP), jal(aFwd), wNop)},
	}
}

func scanText(t *testing.T, path string) (string, error) {
	t.Helper()
	var out strings.Builder
	err := cmdScan(options{bins: multiFlag{path}}, &out)
	return out.String(), err
}

// Finding 2: the scan of a linked program names every site with its number, through the
// stubs it finds itself.
func TestScanProgram(t *testing.T) {
	got, err := scanText(t, testELF(t, testImage{machine: testMachine, funcs: testProgram()}))
	if err != nil {
		t.Fatal(err)
	}
	want := "site\tpkg.Close\t4006\tpkg.fwd\t0x1214\n" +
		"site\tpkg.exit\t4246\tsyscall\t0x1308\n" +
		"stub\tpkg.fwd\t4\tpkg.raw\t0x111c\n" +
		"stub\tpkg.raw\t4\tsyscall\t0x1008\n" +
		"site\tpkg.two\t4003\tpkg.raw\t0x1514\n" +
		"site\tpkg.two\t4004\tpkg.fwd\t0x1524\n"
	if got != want {
		t.Fatalf("listing:\n%s\nwant:\n%s", got, want)
	}
	found, from, err := readFindings([]string{writeText(t, got)})
	if err != nil || len(found) != 6 || from[0] != "listing.txt" || found[0] != (finding{kindSite, "pkg.Close", 4006, true, "pkg.fwd", 0x1214}) {
		t.Fatalf("read back: %v %v %v", found, from, err)
	}
}

func writeText(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "listing.txt")
	if err := writeFile(path, []byte(text)); err != nil {
		t.Fatal(err)
	}
	return path
}

// Finding 2: whatever has no constant number is listed with "?", never left out.
func TestScanUnresolved(t *testing.T) {
	cases := []struct {
		name  string
		add   []testFunc
		loose map[uint32]uint32
		data  []uint32
		want  string
	}{
		{"number from memory, through a stub", []testFunc{{"pkg.lost", aLost, framed(lw(rAT, 0, rA0), sw(rAT, 4, regSP), jal(aFwd), wNop)}}, nil, nil,
			"site\tpkg.lost\t?\tpkg.fwd\t0x1414\n"},
		{"number from memory, at the instruction", []testFunc{{"pkg.lost", aLost, []uint32{lw(regV0, 0, rA0), wSyscall}}}, nil, nil,
			"site\tpkg.lost\t?\tsyscall\t0x1404\n"},
		{"jump into the middle of a function", []testFunc{{"pkg.lost", aLost, []uint32{jal(aExit + 4), wNop}}}, nil, nil,
			"site\tpkg.lost\t?\t" + viaMidJump + "\t0x1400\n"},
		{"a stub as a function value", nil, nil, []uint32{7, aFwd},
			"site\tpkg.fwd\t?\t" + viaFuncValue + "\t0x1100\n"},
		{"a system call outside every function", nil, map[uint32]uint32{0x1600: li(regV0, 4001), 0x1604: wSyscall}, nil,
			"site\t(none)\t?\t" + viaNoFunc + "\t0x1600\nsite\t(none)\t?\t" + viaNoFunc + "\t0x1604\n"},
	}
	for _, c := range cases {
		got, err := scanText(t, testELF(t, testImage{machine: testMachine, funcs: append(testProgram(), c.add...), loose: c.loose, data: c.data}))
		if err != nil || !strings.Contains(got, c.want) || strings.Count(got, "\t"+unresolved+"\t") != strings.Count(c.want, "\n") {
			t.Errorf("%s: %v\n%s\nwant the line(s)\n%s", c.name, err, got, c.want)
		}
	}
	// a call through a register that holds the stub's address is a call of the stub
	viaReg := testFunc{"pkg.reg", aLost, framed(iType(opLui, 0, rA1, 0), iType(opOri, rA1, rA1, aRaw), li(rAT, 4001), sw(rAT, 4, regSP),
		rA1<<21|regRA<<11|fnJalr, wNop)}
	got, err := scanText(t, testELF(t, testImage{machine: testMachine, funcs: append(testProgram(), viaReg)}))
	if err != nil || !strings.Contains(got, "site\tpkg.reg\t4001\tpkg.raw\t0x141c\n") {
		t.Errorf("call through a register: %v\n%s", err, got)
	}
	// a function value of a function that is no stub is nothing to report; nor is a jump
	// past the last function
	quiet := append(testProgram(), testFunc{"pkg.far", 0x1700, []uint32{jmp(0x2000), wNop}})
	if got, err := scanText(t, testELF(t, testImage{machine: testMachine, funcs: quiet, data: []uint32{aExit, aClose}})); err != nil || strings.Contains(got, unresolved) {
		t.Errorf("quiet program: %v\n%s", err, got)
	}
}

// A program the scan cannot read is an error, not an empty listing.
func TestScanRefuses(t *testing.T) {
	if _, err := scanText(t, testELF(t, testImage{machine: testMachine, funcs: testProgram(), stripped: true})); err == nil ||
		!strings.Contains(err.Error(), "no symbol table and no .gopclntab") {
		t.Errorf("stripped program: %v", err)
	}
	if _, err := scanText(t, testELF(t, testImage{machine: elf.EM_386, funcs: testProgram()})); err == nil || !strings.Contains(err.Error(), "not a 32-bit MIPS program") {
		t.Errorf("program of another machine: %v", err)
	}
	none := []testFunc{{"pkg.quiet", aRaw, []uint32{wJrRA, wNop}}}
	if _, err := scanText(t, testELF(t, testImage{machine: testMachine, funcs: none})); err == nil || !strings.Contains(err.Error(), "no system call site") {
		t.Errorf("program without a system call: %v", err)
	}
	if _, err := scanText(t, writeText(t, "not ELF")); err == nil {
		t.Error("a text file scanned")
	}
	good := testELF(t, testImage{machine: testMachine, funcs: testProgram()})
	var out strings.Builder
	for _, table := range []string{tablePclntab, "other"} {
		if err := cmdScan(options{bins: multiFlag{good}, funcs: table}, &out); err == nil {
			t.Errorf("-funcs %s on a program without Go's table accepted", table)
		}
	}
	if err := cmdScan(options{bins: multiFlag{good}, funcs: tableSymtab}, &out); err != nil {
		t.Errorf("-funcs symtab: %v", err)
	}
	if run([]string{"scan"}, &out, &out) != exitUsage || run([]string{"scan", "-bin", "a", "-bin", "b"}, &out, &out) != exitUsage {
		t.Error("scan without exactly one -bin accepted")
	}
}

func TestParseFinding(t *testing.T) {
	for _, bad := range []string{"", "site\tf\t4003\tsyscall", "site\tf\t4003\tsyscall\t0x10\tx", "call\tf\t4003\tsyscall\t0x10",
		"site\t\t4003\tsyscall\t0x10", "site\tf\t4003\t\t0x10", "site\tf\tx\tsyscall\t0x10", "site\tf\t-1\tsyscall\t0x10",
		"site\tf\t4003\tsyscall\tzz", "stub\tf\t?\tsyscall\t0x10", "site\tf\t99999999999\tsyscall\t0x10"} {
		if _, err := parseFinding(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	for _, f := range []finding{{kindSite, "a.b", 4003, true, viaSyscall, 0x10}, {kindSite, "a.(*T).m", 0, false, "x.y", 0xfffffffc}, {kindStub, "a", 4, true, "b", 0}} {
		got, err := parseFinding(f.String())
		if err != nil || got != f {
			t.Errorf("%v read back as %v, %v", f, got, err)
		}
	}
}

func FuzzParseFinding(f *testing.F) {
	f.Add("site\tsyscall.Close\t4006\tsyscall.Syscall\t0xe7f14")
	f.Add("stub\tsyscall.Syscall\t4\tsyscall.RawSyscall6\t0xe8a6c")
	f.Add("site\truntime.runPerThreadSyscall\t?\tx\t0x771a8")
	f.Fuzz(func(t *testing.T, line string) {
		fd, err := parseFinding(line)
		if err != nil {
			return
		}
		if (fd.Kind != kindSite && fd.Kind != kindStub) || fd.Func == "" || fd.Via == "" || (fd.Kind == kindStub && !fd.Known) {
			t.Fatalf("accepted %q as %+v", line, fd)
		}
		again, err := parseFinding(fd.String())
		if err != nil || again != fd {
			t.Fatalf("%q: %+v read back as %+v, %v", line, fd, again, err)
		}
	})
}

// FIX-seccompflip: of the type section (.go.type) only a word proven to be a descriptor's
// Str field (a nameOff) is no function value; an itab's Fun entry there (go1.27 links the
// itabs into .go.type) and every word that is not surely a Str field still is. Other data
// sections (.go.func holds the funcvals) are read as before.
func TestScanFuncValueSections(t *testing.T) {
	line := "site\tpkg.fwd\t?\t" + viaFuncValue + "\t0x1100\n"
	cases := []struct {
		name, sec string
		data      []uint32
		want      bool
	}{
		{"Str field of a type descriptor", typeSecName, typeSection(aFwd, 0x00040419, true), false},
		{"itab Fun[0]", typeSecName, typeSection(aFwd, 0, false), true},
		{"Str field, but no name at the offset", typeSecName, typeSection(aFwd, 0x00040419, false), true},
		{"Str field, but an alignment of 3", typeSecName, typeSection(aFwd, 0x00030419, true), true},
		{"Str field, but kind 0", typeSecName, typeSection(aFwd, 0x00040400, true), true},
		{"bare word", typeSecName, []uint32{7, aFwd}, true},
		{"funcval", ".go.func", []uint32{7, aFwd}, true},
		{"rodata", ".rodata", []uint32{7, aFwd}, true},
		{"noptrdata", ".noptrdata", []uint32{7, aFwd}, true},
		{"data", ".data", []uint32{7, aFwd}, true},
	}
	for _, c := range cases {
		got, err := scanText(t, testELF(t, testImage{machine: testMachine, funcs: testProgram(), data: c.data, dataSec: c.sec}))
		if err != nil || strings.Contains(got, line) != c.want {
			t.Errorf("%s: %v, want the function value line %v\n%s", c.name, err, c.want, got)
		}
	}
}

// typeSection is a type section whose word 7 (byte 28) is str. With kindWord != 0 words 1..8
// are an abi.Type (Size 4, PtrBytes 0, Hash, TFlag/Align/FieldAlign/Kind, Equal 0, GCData 0,
// Str, PtrToThis 0); with kindWord 0 words 4..7 are an itab (Inter, Type, Hash, Fun[0]).
// withName puts an abi.Name ("\x00\x03abc") at the offset str.
func typeSection(str, kindWord uint32, withName bool) []uint32 {
	w := make([]uint32, str/insnBytes+4)
	if kindWord != 0 {
		copy(w[1:], []uint32{4, 0, 0x2faa5545, kindWord, 0, 0, str, 0})
	} else {
		copy(w[4:], []uint32{dataBase + 4, dataBase + 4, 0x1234, str})
	}
	if withName {
		w[str/insnBytes] = 0x00036162
		w[str/insnBytes+1] = 0x63000000
	}
	return w
}
