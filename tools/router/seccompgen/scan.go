package main

import (
	"debug/elf"
	"debug/gosym"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// scan (second narrow round, findings 1 and 2): every system call site of a linked MIPS
// program, with its number. A site is a syscall instruction, or a call of a function that
// passes one of its own argument words on as the number (a "stub": syscall.Syscall,
// syscall.RawSyscall6, internal/runtime/syscall/linux.Syscall6 and whatever else the program
// has; the stubs are found, not listed). The number of a site is a constant, or the site is
// reported with "?" and the gate fails until it is reviewed.
//
// The scan works function by function. The functions come from Go's own table (.gopclntab,
// which a build with -s -w keeps: the shipped program itself is scanned), or from the ELF
// symbol table; "-funcs" picks one, and the gate compares both on a program that has both.
// Code outside every function, a jump into the middle of another function and a stub whose
// address is stored in the program's data (a function value) are reported as "?" too.
//
// Output, one line per finding, tab-separated:
//
//	site	FUNCTION	NUMBER or ?	VIA	PC
//	stub	FUNCTION	ARGUMENT OFFSET	VIA	PC
//
// VIA is "syscall" for the instruction itself, else the stub that was called, else a remark.

const (
	kindSite     = "site"
	kindStub     = "stub"
	viaSyscall   = "syscall"
	viaNoFunc    = "(code outside every function)"
	viaMidJump   = "(jump into the middle of a function)"
	viaFuncValue = "(its address is stored in the data: a function value)"
	unresolved   = "?"
	siteCols     = 5
	// The two sources of the function list (-funcs); tableAuto takes Go's when it is there.
	tableAuto    = ""
	tablePclntab = "pclntab"
	tableSymtab  = "symtab"
	pclntabName  = ".gopclntab"
	typeSecName  = ".go.type"
)

// offsetTable: the the loaded sections whose words are offsets, not addresses (FIX-seccompflip).
// .gopclntab is Go's function table. .go.type is the type descriptors: their nameOff, typeOff
// and textOff fields (runtime/type.go, internal/abi/type.go) are 32-bit offsets from a section
// base, and their only absolute words point at other descriptors, GC masks and the funcvals
// of .go.func, never at code. An offset that happens to equal a stub's address is no function
// value: before this rule internal/runtime/syscall/linux.Syscall6 was reported as one whenever
// the link layout made a type's str field equal its address (six flips). A real function value
// is a funcval word in .go.func, .rodata, .noptrdata or .data, which are all still read.
func offsetTable(name string) bool {
	return name == pclntabName || name == typeSecName
}

// function is one function of the program's symbol table.
type function struct {
	name       string
	addr, size uint32
	scan       funcScan
}

// finding is one output line.
type finding struct {
	Kind, Func string
	Nr         uint32 // the number of a site, the argument offset of a stub
	Known      bool   // false: a site whose number is not a constant
	Via        string
	PC         uint32
}

func (f finding) String() string {
	nr := unresolved
	if f.Known {
		nr = strconv.FormatUint(uint64(f.Nr), 10)
	}
	return fmt.Sprintf("%s\t%s\t%s\t%s\t%#x", f.Kind, f.Func, nr, f.Via, f.PC)
}

// program is what the scan needs of one ELF file.
type program struct {
	funcs  []function
	byAddr map[uint32]int
	// loose is the words of the executable sections that are not zero (a nop, the linker's
	// padding) and lie in no function; stored is the function addresses found as a word of
	// the program's data.
	loose  []uint32
	stored map[uint32]bool
}

// funcSym is one entry of the function list.
type funcSym struct {
	name       string
	addr, size uint64
}

func cmdScan(o options, out io.Writer) error {
	if len(o.bins) != 1 {
		return errors.New("scan takes one -bin")
	}
	p, err := loadProgram(o.bins[0], o.funcs)
	if err != nil {
		return err
	}
	found := p.findings()
	sites := 0
	for _, f := range found {
		fmt.Fprintln(out, f)
		if f.Kind == kindSite {
			sites++
		}
	}
	if sites == 0 {
		return fmt.Errorf("%s: no system call site found in %d functions", o.bins[0], len(p.funcs))
	}
	return nil
}

// loadProgram reads the functions of a 32-bit MIPS ELF file and scans each.
func loadProgram(path, table string) (*program, error) {
	f, err := openFile(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	ef, err := elf.NewFile(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if ef.Machine != elf.EM_MIPS || ef.Class != elf.ELFCLASS32 {
		return nil, fmt.Errorf("%s: not a 32-bit MIPS program (%s, %s)", path, ef.Machine, ef.Class)
	}
	funcs, err := funcTable(ef, table)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	p := &program{byAddr: map[uint32]int{}, stored: map[uint32]bool{}}
	for _, sec := range ef.Sections {
		if sec.Type != elf.SHT_PROGBITS || sec.Flags&elf.SHF_EXECINSTR == 0 {
			continue
		}
		if err := p.addSection(ef, sec, funcs); err != nil {
			return nil, fmt.Errorf("%s: %s: %w", path, sec.Name, err)
		}
	}
	if len(p.funcs) == 0 {
		return nil, fmt.Errorf("%s: no function in an executable section", path)
	}
	if err := p.addData(ef); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return p, nil
}

// funcTable lists the program's functions from Go's table or from the ELF symbol table.
func funcTable(ef *elf.File, table string) ([]funcSym, error) {
	pcln := ef.Section(pclntabName)
	switch {
	case table == tableSymtab, table == tableAuto && pcln == nil:
		return symtabFuncs(ef)
	case table != tableAuto && table != tablePclntab:
		return nil, fmt.Errorf("-funcs %s: want %s or %s", table, tablePclntab, tableSymtab)
	case pcln == nil:
		return nil, errors.New("no " + pclntabName + " section")
	}
	text := ef.Section(".text")
	if text == nil {
		return nil, errors.New("no .text section")
	}
	data, err := pcln.Data()
	if err != nil {
		return nil, err
	}
	tab, err := gosym.NewTable(nil, gosym.NewLineTable(data, text.Addr))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", pclntabName, err)
	}
	out := make([]funcSym, 0, len(tab.Funcs))
	for _, fn := range tab.Funcs {
		// End is where the next function starts: the padding between them belongs to none.
		out = append(out, funcSym{fn.Name, fn.Entry, (fn.End - fn.Entry) &^ (insnBytes - 1)})
	}
	return out, nil
}

func symtabFuncs(ef *elf.File) ([]funcSym, error) {
	syms, err := ef.Symbols()
	if err != nil {
		return nil, fmt.Errorf("no symbol table and no %s (a program without both cannot be scanned): %w", pclntabName, err)
	}
	var out []funcSym
	for _, s := range syms {
		// a size that is no whole number of instructions is a marker of the linker
		// (go:textfipsstart, one byte); its words stay uncovered
		if elf.ST_TYPE(s.Info) == elf.STT_FUNC && s.Size%insnBytes == 0 {
			out = append(out, funcSym{s.Name, s.Value, s.Size})
		}
	}
	return out, nil
}

// addSection scans the functions of one executable section and notes the words that no
// function covers.
func (p *program) addSection(ef *elf.File, sec *elf.Section, funcs []funcSym) error {
	words, err := sectionWords(ef, sec)
	if err != nil {
		return err
	}
	covered := make([]bool, len(words))
	for _, s := range funcs {
		if s.size == 0 || s.addr%insnBytes != 0 || s.addr < sec.Addr || s.addr+s.size > sec.Addr+sec.Size {
			continue
		}
		lo, hi := (s.addr-sec.Addr)/insnBytes, (s.addr-sec.Addr+s.size)/insnBytes
		for i := lo; i < hi; i++ {
			covered[i] = true
		}
		addr, size := uint32(s.addr), uint32(s.size) // #nosec G115 -- inside the section, which ends below 4 GiB
		if _, dup := p.byAddr[addr]; dup {
			continue // a second name for the same code
		}
		p.byAddr[addr] = len(p.funcs)
		p.funcs = append(p.funcs, function{name: s.name, addr: addr, size: size, scan: scanFunc(words[lo:hi], addr)})
	}
	for i, w := range words {
		if !covered[i] && w != insnNop {
			p.loose = append(p.loose, uint32(sec.Addr)+uint32(i)*insnBytes) // #nosec G115 -- as above
		}
	}
	return nil
}

// sectionWords reads an executable section as instructions.
func sectionWords(ef *elf.File, sec *elf.Section) ([]uint32, error) {
	data, err := sec.Data()
	if err != nil {
		return nil, err
	}
	if sec.Addr+sec.Size > 1<<32-1 || sec.Addr%insnBytes != 0 || len(data)%insnBytes != 0 {
		return nil, errors.New("address or size is not a whole number of instructions")
	}
	words := make([]uint32, len(data)/insnBytes)
	for i := range words {
		words[i] = ef.ByteOrder.Uint32(data[i*insnBytes:])
	}
	return words, nil
}

// addData notes every function address that is a word of a loaded data section: the linker
// writes a function value as the address of the function's first instruction. Go's own
// table and the type descriptors are left out (offsetTable: they hold offsets).
func (p *program) addData(ef *elf.File) error {
	for _, sec := range ef.Sections {
		if sec.Type != elf.SHT_PROGBITS || sec.Flags&elf.SHF_ALLOC == 0 || sec.Flags&elf.SHF_EXECINSTR != 0 || offsetTable(sec.Name) {
			continue
		}
		data, err := sec.Data()
		if err != nil {
			return fmt.Errorf("%s: %w", sec.Name, err)
		}
		skip := int((insnBytes - sec.Addr%insnBytes) % insnBytes) // #nosec G115 -- 0..3
		for i := skip; i+insnBytes <= len(data); i += insnBytes {
			w := ef.ByteOrder.Uint32(data[i:])
			if _, ok := p.byAddr[w]; ok {
				p.stored[w] = true
			}
		}
	}
	return nil
}

// numberAt is one place a function hands a system call number on: the syscall instruction
// (target 0) or a call of a stub.
type numberAt struct {
	pc  uint32
	via string
	v   value
}

// numbers lists the places of f, given the stubs known so far (function index to the
// argument offsets that carry the number).
func (p *program) numbers(f *function, stubs map[int]map[uint32]bool) []numberAt {
	var out []numberAt
	for _, r := range f.scan.raw {
		out = append(out, numberAt{r.pc, viaSyscall, r.nr})
	}
	for _, c := range f.scan.calls {
		callee, ok := p.byAddr[c.target]
		if !ok && p.inAnyFunc(c.target) {
			out = append(out, numberAt{c.pc, viaMidJump, value{}})
		}
		if !ok {
			continue // the linker's padding or the end of the text: no code to run
		}
		offs := make([]uint32, 0, len(stubs[callee]))
		for k := range stubs[callee] {
			offs = append(offs, k)
		}
		sort.Slice(offs, func(i, j int) bool { return offs[i] < offs[j] })
		for _, k := range offs {
			out = append(out, numberAt{c.pc, p.funcs[callee].name, c.args.arg(k)})
		}
	}
	return out
}

// findStubs runs to a fixed point: a function that hands one of its own argument words on
// as the number is a stub, and so is every function that hands its argument to a stub.
func (p *program) findStubs() map[int]map[uint32]bool {
	stubs := map[int]map[uint32]bool{}
	for changed := true; changed; {
		changed = false
		for i := range p.funcs {
			changed = p.addStub(i, stubs) || changed
		}
	}
	return stubs
}

// addStub notes the argument words function i hands on as a number; it reports a new one.
func (p *program) addStub(i int, stubs map[int]map[uint32]bool) bool {
	added := false
	for _, n := range p.numbers(&p.funcs[i], stubs) {
		if n.v.kind != valArg || stubs[i][n.v.n] {
			continue
		}
		if stubs[i] == nil {
			stubs[i] = map[uint32]bool{}
		}
		stubs[i][n.v.n] = true
		added = true
	}
	return added
}

// findings is the whole listing of the program, sorted by function and address.
func (p *program) findings() []finding {
	stubs := p.findStubs()
	var out []finding
	for i := range p.funcs {
		f := &p.funcs[i]
		for _, n := range p.numbers(f, stubs) {
			out = append(out, finding{Kind: kindSite, Func: f.name, Nr: n.v.n, Known: n.v.kind == valConst, Via: n.via, PC: n.pc})
			if n.v.kind == valArg {
				out[len(out)-1].Kind, out[len(out)-1].Known = kindStub, true
			}
		}
		if stubs[i] != nil && p.stored[f.addr] {
			out = append(out, finding{Kind: kindSite, Func: f.name, Via: viaFuncValue, PC: f.addr})
		}
	}
	for _, pc := range p.loose {
		out = append(out, finding{Kind: kindSite, Func: "(none)", Via: viaNoFunc, PC: pc})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Func != out[j].Func {
			return out[i].Func < out[j].Func
		}
		return out[i].PC < out[j].PC
	})
	return out
}

// inAnyFunc: addr is inside a function, past its first instruction.
func (p *program) inAnyFunc(addr uint32) bool {
	for i := range p.funcs {
		f := &p.funcs[i]
		if addr > f.addr && addr < f.addr+f.size {
			return true
		}
	}
	return false
}

// readFindings reads scan listings back; byFile names each finding's listing.
func readFindings(paths []string) ([]finding, []string, error) {
	var out []finding
	var from []string
	for _, path := range paths {
		f, err := openFile(path)
		if err != nil {
			return nil, nil, err
		}
		n := len(out)
		err = dataLines(f, path, func(_ int, line string) error {
			fd, err := parseFinding(line)
			out = append(out, fd)
			from = append(from, filepath.Base(path))
			return err
		})
		_ = f.Close()
		if err != nil {
			return nil, nil, err
		}
		if len(out) == n {
			return nil, nil, errors.New(path + ": no system call site (not a scan listing, or the scan found nothing)")
		}
	}
	return out, from, nil
}

func parseFinding(line string) (finding, error) {
	f := strings.Split(line, "\t")
	if len(f) != siteCols || (f[0] != kindSite && f[0] != kindStub) || f[1] == "" || f[3] == "" {
		return finding{}, fmt.Errorf("not a scan line: %q", line)
	}
	fd := finding{Kind: f[0], Func: f[1], Via: f[3]}
	pc, err := strconv.ParseUint(f[4], 0, 32)
	if err != nil {
		return finding{}, fmt.Errorf("bad address in %q", line)
	}
	fd.PC = uint32(pc)
	if f[2] == unresolved && fd.Kind == kindSite {
		return fd, nil
	}
	nr, err := strconv.ParseUint(f[2], 10, 32)
	if err != nil {
		return finding{}, fmt.Errorf("bad number in %q", line)
	}
	fd.Nr, fd.Known = uint32(nr), true
	return fd, nil
}
