package sandbox

import (
	"errors"
	"fmt"
)

// Classic BPF opcodes (linux/filter.h, linux/bpf_common.h).
const (
	bpfLdWAbs = 0x20 // BPF_LD (0x00) | BPF_W (0x00) | BPF_ABS (0x20)
	bpfJeqK   = 0x15 // BPF_JMP (0x05) | BPF_JEQ (0x10) | BPF_K (0x00)
	bpfJgtK   = 0x25 // BPF_JMP | BPF_JGT (0x20) | BPF_K, unsigned
	bpfJgeK   = 0x35 // BPF_JMP | BPF_JGE (0x30) | BPF_K, unsigned
	bpfJsetK  = 0x45 // BPF_JMP | BPF_JSET (0x40) | BPF_K
	bpfAndK   = 0x54 // BPF_ALU (0x04) | BPF_AND (0x50) | BPF_K
	bpfRetK   = 0x06 // BPF_RET (0x06) | BPF_K (0x00)
	// bpfMaxInsns is BPF_MAXINSNS, the kernel's limit for one program.
	bpfMaxInsns = 4096
	// Instructions build writes: the head, and one entry of each kind.
	insnsHead  = 4
	insnsRule  = 7
	insnsEqual = 2
	insnsRange = 4
	insnsTail  = 1
	// auditArchLE is __AUDIT_ARCH_LE (linux/audit.h): set in the arch value of every
	// little-endian ABI, so the arch value itself says how struct seccomp_data is laid out.
	auditArchLE = 0x40000000
	// seccompArgs is the number of arguments in struct seccomp_data.
	seccompArgs = 6
)

// flagRule allows the call nr only while the low 32 bits of its argument arg have none of
// the deny bits and every one of the need bits; otherwise the call gets EPERM.
type flagRule struct {
	nr   uint32
	arg  int
	deny uint32
	need uint32
}

// exactRule allows the call nr only while the low 32 bits of its argument arg are exactly
// value: any other bit set is denied, and every bit of value is needed (RT-1043b2, brief
// RT-1043b 5.4: unshare with exactly CLONE_FS, socket with the domain AF_UNIX). The upper half
// of the argument is not looked at; a 32-bit kernel has none.
func exactRule(nr uint32, arg int, value uint32) flagRule {
	return flagRule{nr: nr, arg: arg, deny: ^value, need: value}
}

// argCond holds while the low 32 bits of argument arg, masked with mask, equal value.
type argCond struct {
	arg   int
	mask  uint32
	value uint32
}

// altRule allows the call nr only while every condition of one of its alternatives holds;
// otherwise the call gets EPERM (package M-01: socket(AF_UNIX, any, any) or socket(AF_INET,
// SOCK_DGRAM with only SOCK_NONBLOCK and SOCK_CLOEXEC beside it, IPPROTO_ICMP); setsockopt at
// SOL_SOCKET with one of three option names). A number has an altRule or a flagRule, never both.
type altRule struct {
	nr   uint32
	alts [][]argCond
}

// allBits is the mask of a condition on the whole low half of an argument.
const allBits = 0xffffffff

// equal is the condition "argument arg is exactly value".
func equal(arg int, value uint32) argCond { return argCond{arg: arg, mask: allBits, value: value} }

// insns is the length of the rule's code: the number test, each alternative's conditions (a
// load, an and unless the mask is whole, a test) and its allow, and the final EPERM.
func (r altRule) insns() int {
	n := 2
	for _, alt := range r.alts {
		n += altInsns(alt)
	}
	return n
}

func altInsns(alt []argCond) int {
	n := 1
	for _, c := range alt {
		n += 2
		if c.mask != allBits {
			n++
		}
	}
	return n
}

// numRange is the numbers lo..hi, both included.
type numRange struct{ lo, hi uint32 }

// spec is everything one filter program is built from.
type spec struct {
	arch  uint32
	rules []flagRule // looked at first: a number here is decided by its rule alone
	alts  []altRule  // looked at next, the same way
	noSys []uint32   // numbers the kernel has that are answered ENOSYS (the caller falls back)
	allow []uint32
	// known is the numbers the kernel's table has, ascending and apart. A number outside gets
	// ENOSYS, as the kernel itself would answer; one inside that is not allowed gets EPERM.
	// Without a table every number that is not allowed gets EPERM.
	known []numRange
}

// argLow is the offset of the low 32 bits of args[n] in struct seccomp_data: the 64-bit
// field is in host byte order, so its low half comes second on big-endian (brief 5.1).
func argLow(arch uint32, n int) uint32 {
	off := uint32(offsetArgs + 8*n) // #nosec G115 -- n is 0..5, checked by spec.check
	if arch&auditArchLE == 0 {
		off += 4
	}
	return off
}

func (s spec) check() error {
	if len(s.allow) == 0 {
		return errors.New("empty allow list")
	}
	if err := s.checkNumbers(); err != nil {
		return err
	}
	for i, r := range s.known {
		if r.lo > r.hi || (i > 0 && r.lo <= s.known[i-1].hi) {
			return fmt.Errorf("known range %d (%d-%d) is not ascending", i, r.lo, r.hi)
		}
	}
	n := insnsHead + insnsRule*len(s.rules) + insnsEqual*(len(s.noSys)+len(s.allow)) + insnsRange*len(s.known) + insnsTail
	for _, r := range s.alts {
		n += r.insns()
	}
	if n > bpfMaxInsns {
		return fmt.Errorf("program of %d instructions is over the limit %d", n, bpfMaxInsns)
	}
	return nil
}

// checkNumbers: every rule is usable and alone for its call, and no number is answered ENOSYS
// and allowed at once.
func (s spec) checkNumbers() error {
	ruled, allowed := map[uint32]bool{}, map[uint32]bool{}
	for _, r := range s.rules {
		if r.arg < 0 || r.arg >= seccompArgs || r.deny == 0 || r.deny&r.need != 0 || ruled[r.nr] {
			return fmt.Errorf("bad or repeated argument rule for %d", r.nr)
		}
		ruled[r.nr] = true
	}
	for _, r := range s.alts {
		if ruled[r.nr] || !r.valid() {
			return fmt.Errorf("bad or repeated argument rule for %d", r.nr)
		}
		ruled[r.nr] = true
	}
	for _, nr := range s.allow {
		allowed[nr] = true
	}
	for _, nr := range s.noSys {
		if ruled[nr] || allowed[nr] {
			return fmt.Errorf("%d is answered ENOSYS and also allowed", nr)
		}
	}
	return nil
}

// valid: at least one alternative, each with at least one condition on an argument 0..5 whose
// value lies inside its mask, and short enough for 8-bit jumps.
func (r altRule) valid() bool {
	if len(r.alts) == 0 || r.insns() > maxAltRuleInsns {
		return false
	}
	for _, alt := range r.alts {
		if len(alt) == 0 {
			return false
		}
		for _, c := range alt {
			if c.arg < 0 || c.arg >= seccompArgs || c.mask == 0 || c.value&^c.mask != 0 {
				return false
			}
		}
	}
	return true
}

// maxAltRuleInsns keeps every jump of an altRule within the 8-bit offsets of classic BPF.
const maxAltRuleInsns = 255

// appendAlt writes an altRule:
//
//	jeq nr ? next : skip the rule
//	for each alternative: for each condition: ld arg; [and mask;] jeq value ? next : next alternative
//	                      ret ALLOW
//	ret EPERM
func appendAlt(prog []sockFilter, arch uint32, r altRule) []sockFilter {
	body := r.insns() - 1
	prog = append(prog, sockFilter{Code: bpfJeqK, Jt: 0, Jf: uint8(body), K: r.nr}) // #nosec G115 -- body <= maxAltRuleInsns, checked by valid
	for _, alt := range r.alts {
		left := altInsns(alt) // instructions of this alternative not yet written
		for _, c := range alt {
			prog = append(prog, sockFilter{Code: bpfLdWAbs, K: argLow(arch, c.arg)})
			left--
			if c.mask != allBits {
				prog = append(prog, sockFilter{Code: bpfAndK, K: c.mask})
				left--
			}
			left--
			// on a mismatch, skip the rest of this alternative (left, its ret ALLOW included)
			prog = append(prog, sockFilter{Code: bpfJeqK, Jt: 0, Jf: uint8(left), K: c.value}) // #nosec G115 -- left < maxAltRuleInsns
		}
		prog = append(prog, sockFilter{Code: bpfRetK, K: seccompRetAllow})
	}
	return append(prog, sockFilter{Code: bpfRetK, K: defaultAction})
}

// build writes the program:
//
//	ld arch; jeq arch ? next : kill; ret KILL_PROCESS
//	ld nr
//	for each rule (flagRule):   jeq nr ? next : skip 6; ld arg; jset deny ? skip 3 : next; and need;
//	                 jeq need ? next : skip 1; ret ALLOW; ret EPERM
//	for each altRule: see appendAlt
//	for each noSys:  jeq n ? next : skip 1; ret ENOSYS
//	for each allow:  jeq n ? next : skip 1; ret ALLOW
//	for each known:  jge lo ? skip 1 : next; ret ENOSYS; jgt hi ? skip 1 : next; ret EPERM
//	ret ENOSYS (ret EPERM without a table)
//
// Every entry has its own ret, so no jump is longer than four instructions and the 8-bit
// jump offsets never overflow. A rule that matched always returns (it may therefore change the
// accumulator), so the accumulator still holds nr wherever the chain goes on.
func build(s spec) ([]sockFilter, error) {
	if err := s.check(); err != nil {
		return nil, err
	}
	prog := []sockFilter{
		{Code: bpfLdWAbs, K: offsetArch},
		{Code: bpfJeqK, Jt: 1, Jf: 0, K: s.arch},
		{Code: bpfRetK, K: seccompRetKillProcess},
		{Code: bpfLdWAbs, K: offsetNr},
	}
	for _, r := range s.rules {
		prog = append(prog,
			sockFilter{Code: bpfJeqK, Jt: 0, Jf: insnsRule - 1, K: r.nr},
			sockFilter{Code: bpfLdWAbs, K: argLow(s.arch, r.arg)},
			sockFilter{Code: bpfJsetK, Jt: 3, Jf: 0, K: r.deny},
			sockFilter{Code: bpfAndK, K: r.need},
			sockFilter{Code: bpfJeqK, Jt: 0, Jf: 1, K: r.need},
			sockFilter{Code: bpfRetK, K: seccompRetAllow},
			sockFilter{Code: bpfRetK, K: defaultAction})
	}
	for _, r := range s.alts {
		prog = appendAlt(prog, s.arch, r)
	}
	prog = appendEqual(prog, s.noSys, noSysAction)
	prog = appendEqual(prog, s.allow, seccompRetAllow)
	for _, r := range s.known {
		prog = append(prog,
			sockFilter{Code: bpfJgeK, Jt: 1, Jf: 0, K: r.lo},
			sockFilter{Code: bpfRetK, K: noSysAction},
			sockFilter{Code: bpfJgtK, Jt: 1, Jf: 0, K: r.hi},
			sockFilter{Code: bpfRetK, K: defaultAction})
	}
	if len(s.known) == 0 {
		return append(prog, sockFilter{Code: bpfRetK, K: defaultAction}), nil
	}
	return append(prog, sockFilter{Code: bpfRetK, K: noSysAction}), nil
}

// appendEqual answers each of the numbers with action.
func appendEqual(prog []sockFilter, numbers []uint32, action uint32) []sockFilter {
	for _, nr := range numbers {
		prog = append(prog,
			sockFilter{Code: bpfJeqK, Jt: 0, Jf: 1, K: nr},
			sockFilter{Code: bpfRetK, K: action})
	}
	return prog
}
