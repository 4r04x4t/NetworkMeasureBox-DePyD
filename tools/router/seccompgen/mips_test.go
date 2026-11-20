package main

import (
	"fmt"
	"testing"
)

// A small assembler for the tests: the encodings of the MIPS32 manual, checked against
// binutils' disassembly of the router build (li v0,4246 is 24021096, lw v0,4(sp) 8fa20004).
const (
	rAT, rV1, rA0, rA1, rS0 = 1, 3, 4, 5, 16
	wSyscall                = 0x0000000c
	wJrRA                   = 0x03e00008
	wNop                    = 0
)

func iType(op, rs, rt, imm uint32) uint32 { return op<<26 | rs<<21 | rt<<16 | imm&0xffff }
func addiu(rt, rs, imm uint32) uint32     { return iType(opAddiu, rs, rt, imm) }
func li(rt, imm uint32) uint32            { return addiu(rt, regZero, imm) }
func lw(rt, off, base uint32) uint32      { return iType(opLw, base, rt, off) }
func sw(rt, off, base uint32) uint32      { return iType(opSw, base, rt, off) }
func jal(target uint32) uint32            { return opJal<<26 | target>>2 }
func jmp(target uint32) uint32            { return opJ<<26 | target>>2 }
func move(rd, rs uint32) uint32           { return rs<<21 | rd<<11 | fnOr } // or rd,rs,zero
func beqz(rs, words uint32) uint32        { return iType(opBeq, rs, regZero, words) }
func neg(n uint32) uint32                 { return 0x10000 - n }

const (
	fnBase = 0x1000
	callee = 0x2000
)

func (v value) String() string {
	switch v.kind {
	case valConst:
		return fmt.Sprintf("const %d", v.n)
	case valArg:
		return fmt.Sprintf("arg %d", v.n)
	}
	return "?"
}

// scanned gives the number at every system call of the function: v0 at each syscall
// instruction, then argument word 4 at each call (the number word of Go's stubs).
func scanned(words []uint32) string {
	s := scanFunc(words, fnBase)
	out := ""
	for _, r := range s.raw {
		out += fmt.Sprintf("syscall: %s; ", r.nr)
	}
	for _, c := range s.calls {
		out += fmt.Sprintf("call %#x: %s; ", c.target, c.args.arg(frameLink))
	}
	return out
}

// scanCase is one function body and what the scan must say about its numbers.
type scanCase struct {
	name  string
	words []uint32
	want  string
}

// with puts Go's prologue of a frame of 24 bytes in front of body.
func with(body ...uint32) []uint32 {
	return append([]uint32{sw(regRA, neg(24), regSP), addiu(regSP, regSP, neg(24)), sw(regRA, 0, regSP)}, body...)
}

// knownCases: the shapes the Go toolchain emits (runtime.exit, syscall.rawVforkSyscall,
// internal/runtime/syscall/linux.Syscall6, syscall.Close, syscall.Syscall): a constant or an
// argument word is found.
func knownCases() []scanCase {
	return []scanCase{
		{"constant in v0", []uint32{lw(rA0, 4, regSP), li(regV0, 4246), wSyscall}, "syscall: const 4246; "},
		{"two calls, each its own number", []uint32{li(regV0, 4020), wSyscall, move(rA0, regV0), li(regV0, 4037), wSyscall},
			"syscall: const 4020; syscall: const 4037; "},
		{"v0 after a system call is the result", []uint32{li(regV0, 4020), wSyscall, wSyscall}, "syscall: const 4020; syscall: ?; "},
		{"number from the first argument, no frame", []uint32{lw(regV0, 4, regSP), wSyscall}, "syscall: arg 4; "},
		{"number from the first argument, frame 24", with(lw(regV0, 28, regSP), move(rV1, regZero), wSyscall), "syscall: arg 4; "},
		{"number from the second argument", with(lw(regV0, 32, regSP), wSyscall), "syscall: arg 8; "},
		{"a local is no argument", with(lw(regV0, 20, regSP), wSyscall), "syscall: ?; "},
		{"constant through a register move", []uint32{li(rAT, 4003), move(regV0, rAT), wSyscall}, "syscall: const 4003; "},
		{"lui and ori", []uint32{iType(opLui, 0, rAT, 1), iType(opOri, rAT, regV0, 0x2345), wSyscall}, "syscall: const 74565; "},
		{"number from memory", []uint32{lw(regV0, 0, rA0), wSyscall}, "syscall: ?; "},
		{"number computed", []uint32{li(regV0, 4000), rA0<<21 | regV0<<16 | regV0<<11 | fnAddu, wSyscall}, "syscall: ?; "},
		{"call with a constant number", with(li(rAT, 4006), sw(rAT, 4, regSP), lw(rAT, 28, regSP), sw(rAT, 8, regSP), jal(callee), wNop),
			"call 0x2000: const 4006; "},
		{"call that hands its own argument on", with(lw(rAT, 28, regSP), sw(rAT, 4, regSP), jal(callee), wNop), "call 0x2000: arg 4; "},
		{"call with a number from memory", with(lw(rAT, 0, rA0), sw(rAT, 4, regSP), jal(callee), wNop), "call 0x2000: ?; "},
		{"call without a stored number", with(jal(callee), wNop), "call 0x2000: ?; "},
		{"second call: the first one's words are gone", with(li(rAT, 4006), sw(rAT, 4, regSP), jal(callee), wNop, jal(callee), wNop),
			"call 0x2000: const 4006; call 0x2000: ?; "},
		{"jump out of a function without a frame", []uint32{jmp(callee), wNop}, "call 0x2000: arg 4; "},
		{"jump inside the function is no call", []uint32{jmp(fnBase + 8), wNop, li(regV0, 4001), wSyscall}, "syscall: const 4001; "},
	}
}

// unknownCases: every reason the scan must not conclude anything, next to what stays known.
func unknownCases() []scanCase {
	return []scanCase{
		{"a branch target between number and call", []uint32{beqz(rA0, 2), wNop, li(regV0, 4001), wSyscall}, "syscall: ?; "},
		{"a branch not taken keeps the line", []uint32{li(regV0, 4001), beqz(rA0, 2), wNop, wSyscall, wJrRA, wNop}, "syscall: const 4001; "},
		{"after a return nothing is known", []uint32{li(regV0, 4001), wJrRA, wNop, wSyscall}, "syscall: ?; "},
		{"a used delay slot", with(li(rAT, 4006), sw(rAT, 4, regSP), jal(callee), sw(rA0, 4, regSP)), "call 0x2000: ?; "},
		{"a system call in a delay slot", []uint32{li(regV0, 4001), wJrRA, wSyscall}, "syscall: ?; "},
		{"an instruction without a rule", []uint32{li(regV0, 4001), 0x12 << 26, wSyscall}, "syscall: ?; "},
		{"argument word stored to elsewhere in the function", []uint32{beqz(rA0, 2), wNop, sw(rA1, 4, regSP), lw(regV0, 4, regSP), wSyscall},
			"syscall: ?; "},
		{"argument word whose address is taken", []uint32{addiu(rA0, regSP, 4), lw(regV0, 4, regSP), wSyscall}, "syscall: ?; "},
		{"address of a later word does not reach the number", []uint32{addiu(rA0, regSP, 8), lw(regV0, 4, regSP), wSyscall}, "syscall: arg 4; "},
		{"stack pointer copied", []uint32{move(rA0, regSP), lw(regV0, 4, regSP), wSyscall}, "syscall: ?; "},
		{"stack pointer stored", []uint32{sw(regSP, 0, rA0), lw(regV0, 4, regSP), wSyscall}, "syscall: ?; "},
		{"the stack check compares only", []uint32{rAT<<21 | regSP<<16 | rAT<<11 | fnSltu, lw(regV0, 4, regSP), wSyscall}, "syscall: arg 4; "},
		{"odd stack pointer: constants stay, stack words go", []uint32{addiu(regSP, regSP, 32), lw(regV0, 4, regSP), wSyscall, li(regV0, 4001), wSyscall},
			"syscall: ?; syscall: const 4001; "},
		{"two frames", with(addiu(regSP, regSP, neg(8)), lw(regV0, 36, regSP), wSyscall), "syscall: ?; "},
		{"jump through a register", []uint32{li(regV0, 4001), wSyscall, rS0<<21 | fnJr, wNop}, "syscall: ?; "},
		{"frame released before the return", with(addiu(regSP, regSP, 24), lw(regV0, 4, regSP), wSyscall, wJrRA, wNop, lw(regV0, 28, regSP), wSyscall),
			"syscall: arg 4; syscall: arg 4; "},
	}
}

// Finding 2: what the scan may conclude, and every reason it must not.
func TestScanFunc(t *testing.T) {
	for _, c := range append(knownCases(), unknownCases()...) {
		if got := scanned(c.words); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// The scan never fails on any words: it is run over whatever the linker wrote.
func FuzzScanFunc(f *testing.F) {
	f.Add([]byte{0x24, 0x02, 0x10, 0x96, 0, 0, 0, 0x0c})
	f.Add([]byte{0x8f, 0xa2, 0, 4, 0, 0, 0, 0x0c, 0x03, 0xe0, 0, 8})
	f.Add([]byte{0x0c, 0, 0x08, 0, 0x27, 0xbd, 0xff, 0xe8, 0x10, 0, 0xff, 0xff})
	f.Fuzz(func(t *testing.T, b []byte) {
		words := make([]uint32, len(b)/insnBytes)
		for i := range words {
			words[i] = uint32(b[4*i])<<24 | uint32(b[4*i+1])<<16 | uint32(b[4*i+2])<<8 | uint32(b[4*i+3])
		}
		s := scanFunc(words, fnBase)
		n := 0
		for _, w := range words {
			if (insn{w: w}).isSyscall() {
				n++
			}
		}
		if len(s.raw) != n {
			t.Fatalf("%d syscall instructions, %d sites", n, len(s.raw))
		}
		for _, c := range s.calls {
			_ = c.args.arg(frameLink)
		}
	})
}
