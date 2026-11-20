package main

// A scan of one MIPS32 function for its system call sites (checker findings 1 and 2 of the
// second narrow round). It follows the instructions in address order and keeps what is known
// in each straight line of code: registers and stack slots that hold a constant or one of the
// function's own incoming argument words. Everything else is unknown, and whatever the scan
// does not understand makes it forget, never guess:
//
//   - at every branch target, after every call and every jump, all knowledge is dropped;
//   - an instruction it has no rule for drops all knowledge;
//   - a branch, jump or call whose delay slot is not a nop makes the rest of that line blind
//     (Go's assembler always fills the slot with a nop);
//   - a function that moves its stack pointer in a way other than one "addiu sp,sp,-N" at
//     entry and "addiu sp,sp,N" before a return has no known stack word at all (only a
//     constant the same line of code put into a register counts there);
//   - a function that jumps through a register other than ra (a jump table) has nothing known;
//   - an argument word the function stores to anywhere, or whose address (or that of a word
//     below it in the argument area) it takes, is not an argument any more; a function that
//     uses sp as a plain operand has none.
//
// Limits, by design: a store through a register other than sp is taken not to hit the
// outgoing argument words at the bottom of the frame (Go never takes their address), and
// code laid out after the frame is set up is taken to run with the frame.

const (
	regZero = 0
	regV0   = 2 // the system call number on o32
	regSP   = 29
	regRA   = 31
	numRegs = 32
	// insnNop is sll zero,zero,0; insnSyscallMask/insnSyscall match "syscall" with any code.
	insnNop         = 0
	insnSyscallMask = 0xfc00003f
	insnSyscall     = 0x0000000c
	insnBytes       = 4
	// frameLink is the word at 0(sp) of a Go frame on MIPS (the saved return address): the
	// first argument word of a function is at frameLink above the caller's stack pointer.
	frameLink = 4
)

// Opcodes (bits 31..26) and SPECIAL function codes (bits 5..0) the scan has rules for.
const (
	opSpecial  = 0x00
	opRegimm   = 0x01
	opJ        = 0x02
	opJal      = 0x03
	opBeq      = 0x04
	opBgtz     = 0x07
	opBeql     = 0x14
	opBgtzl    = 0x17
	opAddi     = 0x08
	opAddiu    = 0x09
	opXori     = 0x0e
	opOri      = 0x0d
	opLui      = 0x0f
	opSpecial2 = 0x1c
	opSpecial3 = 0x1f
	opLb       = 0x20
	opLw       = 0x23
	opLwr      = 0x26
	opSb       = 0x28
	opSw       = 0x2b
	opSwr      = 0x2e
	opLl       = 0x30
	opSc       = 0x38
	fnJr       = 0x08
	fnJalr     = 0x09
	fnAddu     = 0x21
	fnOr       = 0x25
	fnSlt      = 0x2a
	fnSltu     = 0x2b
	// REGIMM rt values: bltz 0, bgez 1 are plain branches; 0x10 and 0x11 link (a call).
	rtBgez   = 0x01
	rtBltzal = 0x10
	rtBgezal = 0x11
)

type valKind uint8

const (
	valUnknown valKind = iota
	valConst
	valArg // n is the offset of an incoming argument word from the stack pointer at entry
)

// value is what the scan knows about one register or stack word.
type value struct {
	kind valKind
	n    uint32
}

// insn is one decoded instruction word.
type insn struct {
	w, pc uint32
}

func (i insn) op() uint32  { return i.w >> 26 }
func (i insn) rs() uint32  { return i.w >> 21 & 31 }
func (i insn) rt() uint32  { return i.w >> 16 & 31 }
func (i insn) rd() uint32  { return i.w >> 11 & 31 }
func (i insn) fn() uint32  { return i.w & 63 }
func (i insn) imm() uint32 { return i.w & 0xffff }

// simm is the immediate, sign-extended.
func (i insn) simm() uint32 { return uint32(int32(int16(i.w & 0xffff))) } // #nosec G115 -- the low 16 bits, sign-extended on purpose

func (i insn) isSyscall() bool { return i.w&insnSyscallMask == insnSyscall }

// jumpTarget is the target of j and jal.
func (i insn) jumpTarget() uint32 { return (i.pc+insnBytes)&0xf0000000 | i.w&0x03ffffff<<2 }

// branchTarget is the target of a conditional branch.
func (i insn) branchTarget() uint32 { return i.pc + insnBytes + i.simm()<<2 }

// isBranch: beq, bne, blez, bgtz, bltz, bgez (no link, no "likely" form).
func (i insn) isBranch() bool {
	op := i.op()
	return (op >= opBeq && op <= opBgtz) || (op == opRegimm && i.rt() <= rtBgez)
}

// always: a branch that is always taken (beq with both registers the same, as "b" is written).
func (i insn) always() bool { return i.op() == opBeq && i.rs() == i.rt() }

// control: the instruction has a delay slot.
func (i insn) control() bool {
	switch {
	case i.isBranch(), i.op() == opJ, i.op() == opJal:
		return true
	case i.op() == opSpecial:
		return i.fn() == fnJr || i.fn() == fnJalr
	case i.op() == opRegimm:
		return true // every other REGIMM form with a target: linking and "likely" branches
	}
	return false
}

// state is what is known at one point of a straight line of code.
type state struct {
	reg   [numRegs]value
	slots map[uint32]value // words written at offset(sp)
	cur   uint32           // how far sp is below its value at entry
	blind bool             // nothing may be concluded until the next reset
	lost  *lostArgs        // shared by every state of one function
}

// lostArgs is the argument words of one function that may not hold what the caller put there.
type lostArgs struct {
	word map[uint32]bool // stored to somewhere in the function
	from uint32          // every word from this offset on (an address was taken); 0 = none
	all  bool
}

func (l *lostArgs) has(k uint32) bool {
	return l.all || l.word[k] || (l.from != 0 && k >= l.from)
}

func (l *lostArgs) addrTaken(k uint32) {
	if l.from == 0 || k < l.from {
		l.from = k
	}
}

// known drops an argument word that is lost.
func (l *lostArgs) known(v value) value {
	if v.kind == valArg && l.has(v.n) {
		return value{}
	}
	return v
}

func (s *state) reset() {
	s.reg = [numRegs]value{}
	s.slots = map[uint32]value{}
	s.blind = false
}

func (s *state) get(r uint32) value {
	if r == regZero {
		return value{valConst, 0}
	}
	if s.blind {
		return value{}
	}
	return s.reg[r]
}

func (s *state) set(r uint32, v value) {
	if r != regZero {
		s.reg[r] = v
	}
}

// load is the word at off(sp): what was stored there, or an incoming argument word.
func (s *state) load(off uint32) value {
	if s.blind {
		return value{}
	}
	if v, ok := s.slots[off]; ok {
		return v
	}
	if off >= s.cur+frameLink && off-s.cur < 1<<15 {
		return value{valArg, off - s.cur}
	}
	return value{}
}

// snapshot is the stack words as a callee sees them: its argument word k is at k(sp) here.
func (s *state) snapshot() *state {
	c := &state{slots: make(map[uint32]value, len(s.slots)), cur: s.cur, blind: s.blind, lost: s.lost}
	for k, v := range s.slots {
		c.slots[k] = v
	}
	return c
}

// rawSite is one syscall instruction and what v0 held.
type rawSite struct {
	pc uint32
	nr value
}

// arg is the callee's argument word k at a call site, read after the whole function was
// scanned (the lost words are complete only then).
func (s *state) arg(k uint32) value { return s.lost.known(s.load(k)) }

// callSite is one jal, one jump or branch that leaves the function, or one jump through a
// register that holds a constant address.
type callSite struct {
	pc, target uint32
	args       *state
}

// funcScan is the result for one function.
type funcScan struct {
	raw   []rawSite
	calls []callSite
}

// scanner walks one function.
type scanner struct {
	words   []uint32
	base    uint32 // address of words[0]
	targets map[uint32]bool
	st      state
	frame   uint32 // the N of the function's "addiu sp,sp,-N", 0 before it is seen
	odd     bool   // the stack pointer moved in a way the scan has no rule for
	wild    bool   // a jump through a register: any instruction may be a target
	out     funcScan
}

func (sc *scanner) end() uint32 { return sc.base + uint32(len(sc.words))*insnBytes } // #nosec G115 -- a function is far below 4 GiB

func (sc *scanner) inside(addr uint32) bool { return addr >= sc.base && addr < sc.end() }

func (sc *scanner) at(i int) insn {
	return insn{w: sc.words[i], pc: sc.base + uint32(i)*insnBytes} // #nosec G115 -- as end
}

// scanFunc scans the instructions of one function that starts at base.
func scanFunc(words []uint32, base uint32) funcScan {
	sc := &scanner{words: words, base: base, targets: map[uint32]bool{}}
	sc.st.lost = &lostArgs{word: map[uint32]bool{}}
	for i := range words {
		in := sc.at(i)
		switch {
		case in.isBranch(), in.op() == opRegimm, in.op() >= opBeql && in.op() <= opBgtzl:
			sc.targets[in.branchTarget()] = true
		case in.op() == opJ && sc.inside(in.jumpTarget()):
			sc.targets[in.jumpTarget()] = true
		}
	}
	sc.st.reset()
	for i := 0; i < len(words); i++ {
		in := sc.at(i)
		if sc.targets[in.pc] {
			sc.st.reset()
		}
		if in.control() {
			sc.transfer(in, i)
			i++ // the delay slot was looked at by transfer
			continue
		}
		sc.plain(in)
	}
	sc.finish()
	return sc.out
}

// finish drops what the whole function showed to be unknown: lost argument words; every
// stack word of a function with an odd stack pointer (a constant put into v0 by the line of
// code itself stays known: it does not depend on the frame); everything after a wild jump.
func (sc *scanner) finish() {
	sc.st.lost.all = sc.st.lost.all || sc.odd
	for i := range sc.out.raw {
		sc.out.raw[i].nr = sc.st.lost.known(sc.out.raw[i].nr)
		if sc.wild {
			sc.out.raw[i].nr = value{}
		}
	}
	for i := range sc.out.calls {
		sc.out.calls[i].args.blind = sc.out.calls[i].args.blind || sc.odd || sc.wild
	}
}

// transfer handles a branch, jump or call and its delay slot.
func (sc *scanner) transfer(in insn, i int) {
	slotPC := in.pc + insnBytes
	if i+1 < len(sc.words) && sc.words[i+1] != insnNop {
		// A used delay slot: it runs before the target does, and may be a system call itself.
		sc.st.blind = true
		sc.plain(sc.at(i + 1))
		sc.st.blind = true
	}
	if in.op() == opSpecial && in.fn() == fnJr && in.rs() != regRA {
		sc.wild = true // a jump table or a tail call through a register: targets unknown
	}
	if target, ok := sc.leaves(in); ok {
		sc.out.calls = append(sc.out.calls, callSite{pc: in.pc, target: target, args: sc.st.snapshot()})
	}
	if in.isBranch() && !in.always() && !sc.targets[slotPC] && !sc.st.blind {
		return // not taken: the line goes on with what is known
	}
	sc.st.reset()
	sc.st.cur = sc.frame // code after a return or a jump runs inside the frame again
}

// leaves reports the target of a call, or of a jump or branch out of the function.
func (sc *scanner) leaves(in insn) (uint32, bool) {
	switch op := in.op(); {
	case op == opJal:
		return in.jumpTarget(), true
	case op == opJ:
		return in.jumpTarget(), !sc.inside(in.jumpTarget())
	case op == opRegimm && (in.rt() == rtBltzal || in.rt() == rtBgezal):
		return in.branchTarget(), true
	case in.isBranch(), op == opRegimm:
		return in.branchTarget(), !sc.inside(in.branchTarget())
	case op == opSpecial && in.rs() != regRA:
		// jr or jalr through a register that holds a constant: a call of that address
		v := sc.st.get(in.rs())
		return v.n, v.kind == valConst && !sc.inside(v.n)
	}
	return 0, false
}

// plain handles an instruction without a delay slot.
func (sc *scanner) plain(in insn) {
	if in.isSyscall() {
		sc.out.raw = append(sc.out.raw, rawSite{pc: in.pc, nr: sc.st.get(regV0)})
		sc.st.reg = [numRegs]value{} // the kernel returns in v0 and a3 and may change the temporaries
		return
	}
	if in.w == insnNop || sc.movesSP(in) {
		return
	}
	switch op := in.op(); {
	case op == opSpecial:
		sc.special(in)
	case op >= opAddi && op <= opLui:
		sc.immediate(in)
	case op >= opLb && op <= opLwr, op == opLl:
		sc.loadInsn(in)
	case op >= opSb && op <= opSwr, op == opSc:
		sc.storeInsn(in)
	case op == opSpecial2:
		sc.st.set(in.rd(), value{})
	case op == opSpecial3:
		sc.st.set(in.rd(), value{})
		sc.st.set(in.rt(), value{})
	default:
		sc.st.reset()
		sc.st.blind = true
	}
}

// immediate handles addi, addiu, slti, sltiu, andi, ori, xori and lui.
func (sc *scanner) immediate(in insn) {
	op, src := in.op(), sc.st.get(in.rs())
	if in.rs() == regSP && op != opLui {
		sc.spOperand(in, op == opAddi || op == opAddiu)
	}
	switch {
	case op == opAddi || op == opAddiu:
		sc.st.set(in.rt(), addConst(src, in.simm()))
	case op == opOri:
		sc.st.set(in.rt(), orConst(src, in.imm()))
	case op == opLui:
		sc.st.set(in.rt(), value{valConst, in.imm() << 16})
	default:
		sc.st.set(in.rt(), value{})
	}
}

// spOperand: the stack pointer is used as a value. As sp+imm it is the address of one word;
// an address in the argument area loses that word and the ones above it, any other use
// loses them all.
func (sc *scanner) spOperand(in insn, address bool) {
	off := in.simm()
	switch {
	case !address:
		sc.st.lost.all = true
	case off >= sc.st.cur+frameLink && off-sc.st.cur < 1<<15:
		sc.st.lost.addrTaken(off - sc.st.cur)
	}
}

// writesSP: the instruction has the stack pointer as its destination.
func writesSP(in insn) bool {
	switch op := in.op(); {
	case op == opSpecial, op == opSpecial2:
		return in.rd() == regSP
	case op == opSpecial3:
		return in.rd() == regSP || in.rt() == regSP
	case op >= opAddi && op <= opLui, op >= opLb && op <= opLwr, op == opLl, op == opSc:
		return in.rt() == regSP
	}
	return false
}

// movesSP handles every instruction that writes the stack pointer; it reports whether in was one.
func (sc *scanner) movesSP(in insn) bool {
	if !writesSP(in) {
		return false
	}
	n, adjust := in.simm(), in.op() == opAddiu && in.rs() == regSP
	switch {
	case adjust && int32(n) < 0 && sc.frame == 0 && sc.st.cur == 0: // #nosec G115 -- the sign is the question
		sc.frame = -n
		sc.st.cur = sc.frame
	case adjust && n == sc.st.cur && n != 0:
		sc.st.cur = 0
	default:
		sc.odd = true
	}
	sc.st.slots = map[uint32]value{} // every offset means another word now
	return true
}

func (sc *scanner) special(in insn) {
	compare := in.fn() == fnSlt || in.fn() == fnSltu // the stack check: a truth value, no address
	if (in.rs() == regSP || in.rt() == regSP) && !compare {
		sc.st.lost.all = true
	}
	a, b := sc.st.get(in.rs()), sc.st.get(in.rt())
	zero := value{valConst, 0}
	switch {
	case (in.fn() == fnOr || in.fn() == fnAddu) && b == zero:
		sc.st.set(in.rd(), a)
	case (in.fn() == fnOr || in.fn() == fnAddu) && a == zero:
		sc.st.set(in.rd(), b)
	default:
		// every other SPECIAL form writes rd or nothing (rd is then zero or part of a trap code)
		sc.st.set(in.rd(), value{})
	}
}

func (sc *scanner) loadInsn(in insn) {
	if in.op() == opLw && in.rs() == regSP {
		sc.st.set(in.rt(), sc.st.load(in.simm()))
		return
	}
	sc.st.set(in.rt(), value{})
}

func (sc *scanner) storeInsn(in insn) {
	v := sc.st.get(in.rt())
	if in.rt() == regSP {
		sc.st.lost.all = true // the stack pointer itself goes to memory
	}
	if in.op() == opSc {
		sc.st.set(in.rt(), value{}) // sc writes its result into rt
	}
	if in.rs() != regSP {
		return
	}
	off := in.simm()
	if off >= sc.st.cur+frameLink && off-sc.st.cur < 1<<15 {
		sc.st.lost.word[(off-sc.st.cur)&^(insnBytes-1)] = true
	}
	if in.op() == opSw && off%insnBytes == 0 {
		sc.st.slots[off] = v
		return
	}
	sc.st.slots = map[uint32]value{} // a partial store into the frame
}

func addConst(v value, c uint32) value {
	if v.kind == valConst {
		return value{valConst, v.n + c}
	}
	return value{}
}

func orConst(v value, c uint32) value {
	if v.kind == valConst {
		return value{valConst, v.n | c}
	}
	return value{}
}
