package sandbox

import (
	"encoding/binary"
	"syscall"
	"testing"
	"unsafe"
)

const (
	archMips   = 8          // AUDIT_ARCH_MIPS, big-endian
	archMipsel = 0x40000008 // AUDIT_ARCH_MIPSEL
	retEPERM   = seccompRetErrno | uint32(syscall.EPERM)
	retENOSYS  = seccompRetErrno | uint32(syscall.ENOSYS)
	// goThreadFlags is cloneFlags of runtime/os_linux.go: VM, FS, FILES, SIGHAND, SYSVSEM, THREAD.
	goThreadFlags = 0x100 | 0x200 | 0x400 | 0x800 | 0x40000 | 0x10000
)

// call is one system call as the kernel hands it to a filter.
type call struct {
	arch, nr uint32
	args     [seccompArgs]uint64
}

// data lays the call out as struct seccomp_data { int nr; __u32 arch; __u64 ip; __u64 args[6]; }
// in the byte order of its arch, as the kernel of that arch does.
func (c call) data() ([]byte, binary.ByteOrder) {
	var order binary.ByteOrder = binary.BigEndian
	if c.arch&auditArchLE != 0 {
		order = binary.LittleEndian
	}
	b := make([]byte, offsetArgs+8*seccompArgs)
	order.PutUint32(b[offsetNr:], c.nr)
	order.PutUint32(b[offsetArch:], c.arch)
	for i, a := range c.args {
		order.PutUint64(b[offsetArgs+8*i:], a)
	}
	return b, order
}

// run interprets the subset of classic BPF build emits over one call.
func run(t *testing.T, prog []sockFilter, c call) uint32 {
	t.Helper()
	data, order := c.data()
	var acc uint32
	for pc := 0; pc < len(prog); pc++ {
		in := prog[pc]
		jump := func(yes bool) {
			if yes {
				pc += int(in.Jt)
			} else {
				pc += int(in.Jf)
			}
		}
		switch in.Code {
		case bpfLdWAbs:
			if in.K%4 != 0 || int(in.K)+4 > len(data) {
				t.Fatalf("load of offset %d", in.K)
			}
			acc = order.Uint32(data[in.K:])
		case bpfJeqK:
			jump(acc == in.K)
		case bpfJgtK:
			jump(acc > in.K)
		case bpfJgeK:
			jump(acc >= in.K)
		case bpfJsetK:
			jump(acc&in.K != 0)
		case bpfAndK:
			acc &= in.K
		case bpfRetK:
			return in.K
		default:
			t.Fatalf("opcode %#x at %d", in.Code, pc)
		}
	}
	t.Fatal("program fell off its end")
	return 0
}

func mustBuild(t *testing.T, s spec) []sockFilter {
	t.Helper()
	prog, err := build(s)
	if err != nil {
		t.Fatal(err)
	}
	return prog
}

// A3-R07 and M2: a foreign arch is killed, listed numbers are allowed, a number of the
// kernel's table that is not listed gets EPERM, a number outside the table gets ENOSYS.
func TestProgram(t *testing.T) {
	s := spec{arch: archMips, allow: []uint32{4003, 4004, 4192}, noSys: []uint32{4195},
		known: []numRange{{4000, 4010}, {4190, 4200}, {4300, 4300}}}
	prog := mustBuild(t, s)
	cases := []struct {
		arch, nr, want uint32
	}{
		{archMips, 4003, seccompRetAllow},
		{archMips, 4004, seccompRetAllow},
		{archMips, 4192, seccompRetAllow},
		{archMips, 4000, retEPERM},
		{archMips, 4002, retEPERM},
		{archMips, 4005, retEPERM},
		{archMips, 4010, retEPERM},
		{archMips, 4190, retEPERM},
		{archMips, 4191, retEPERM},
		{archMips, 4193, retEPERM},
		{archMips, 4200, retEPERM},
		{archMips, 4300, retEPERM},
		{archMips, 4195, retENOSYS}, // in the table, answered ENOSYS on purpose
		{archMips, 0, retENOSYS},
		{archMips, 3999, retENOSYS},
		{archMips, 4011, retENOSYS},
		{archMips, 4189, retENOSYS},
		{archMips, 4201, retENOSYS},
		{archMips, 4299, retENOSYS},
		{archMips, 4301, retENOSYS},
		{archMips, 0xffffffff, retENOSYS},
		{archMipsel, 4003, seccompRetKillProcess}, // mipsel on a mips filter
		{0xC000003E, 4003, seccompRetKillProcess},
		{0, 4192, seccompRetKillProcess},
	}
	for _, c := range cases {
		if got := run(t, prog, call{arch: c.arch, nr: c.nr}); got != c.want {
			t.Errorf("arch %#x nr %d: %#x, want %#x", c.arch, c.nr, got, c.want)
		}
	}
	// Without a table nothing can be told apart: every other number gets EPERM.
	s.known = nil
	prog = mustBuild(t, s)
	for _, nr := range []uint32{0, 4002, 4011, 0xffffffff} {
		if got := run(t, prog, call{arch: archMips, nr: nr}); got != retEPERM {
			t.Errorf("no table, nr %d: %#x", nr, got)
		}
	}
}

// M3 and finding 3 of the second round: a rule on the clone flags refuses every namespace
// flag and every clone without CLONE_THREAD (a fork), and lets the runtime's thread creation
// through, in the big-endian layout of the router (low half of the argument at 16+4) and in
// the little-endian one (at 16).
func TestCloneRule(t *testing.T) {
	const nrClone, sigchld = 4120, 18
	// goPidfdProbe is the clone of syscall.doCheckClonePidfd: VFORK, VM, PIDFD.
	const goPidfdProbe = 0x4000 | 0x100 | 0x1000
	newFlags := map[string]uint64{"NEWTIME": 0x80, "NEWNS": 0x20000, "NEWCGROUP": 0x02000000, "NEWUTS": 0x04000000,
		"NEWIPC": 0x08000000, "NEWUSER": 0x10000000, "NEWPID": 0x20000000, "NEWNET": 0x40000000}
	for _, arch := range []uint32{archMips, archMipsel} {
		prog := mustBuild(t, spec{arch: arch, allow: []uint32{4003, nrClone},
			rules: []flagRule{{nr: nrClone, arg: 0, deny: cloneNewMask, need: cloneThread}}, known: []numRange{{4000, 4440}}})
		clone := func(flags uint64) uint32 {
			// every other argument is all ones: only the flags may decide
			c := call{arch: arch, nr: nrClone, args: [seccompArgs]uint64{flags, ^uint64(0), ^uint64(0), ^uint64(0), ^uint64(0), ^uint64(0)}}
			return run(t, prog, c)
		}
		var all uint64
		for name, f := range newFlags {
			all |= f
			if got := [3]uint32{clone(f), clone(f | goThreadFlags), clone(f | sigchld)}; got != [3]uint32{retEPERM, retEPERM, retEPERM} {
				t.Errorf("arch %#x clone with %s, alone, as a thread, as a fork: %#x, want EPERM", arch, name, got)
			}
		}
		if all != cloneNewMask {
			t.Errorf("cloneNewMask %#x, the eight flags are %#x", cloneNewMask, all)
		}
		// 0x80000000 is CLONE_IO, the highest flag and not a namespace one.
		for _, flags := range []uint64{goThreadFlags, cloneThread, cloneThread | 0x80000000, goThreadFlags | 0xffffffff00000000} {
			if got := clone(flags); got != seccompRetAllow {
				t.Errorf("arch %#x clone(%#x): %#x, want allow", arch, flags, got)
			}
		}
		// Without CLONE_THREAD the call makes a process: a fork (SIGCHLD), a bare clone, Go's
		// pidfd probe, the thread flags with that one bit missing, the bit in the upper half only.
		for _, flags := range []uint64{sigchld, 0, 0x80000000, goPidfdProbe, goPidfdProbe | sigchld,
			goThreadFlags &^ cloneThread, cloneThread << 32, ^uint64(cloneThread) &^ cloneNewMask} {
			if got := clone(flags); got != retEPERM {
				t.Errorf("arch %#x clone(%#x) without CLONE_THREAD: %#x, want EPERM", arch, flags, got)
			}
		}
		// the rule is about clone only: read stays allowed whatever its first argument is
		if got := run(t, prog, call{arch: arch, nr: 4003, args: [seccompArgs]uint64{cloneNewMask}}); got != seccompRetAllow {
			t.Errorf("arch %#x read: %#x", arch, got)
		}
	}
}

// B-R15 (RT-1043b2, brief RT-1043b 5.4 and 5.3): a rule for one exact value of an argument, as
// the router's filter has for unshare (exactly CLONE_FS) and socket (the domain AF_UNIX),
// interpreted in the big-endian layout of the router (the low half of the argument at 16+4)
// and in the little-endian one (at 16). With the offset of the other byte order the rule
// would read the argument's empty upper half and refuse the one allowed form.
func TestExactRule(t *testing.T) {
	const nrSocket, nrUnshare, cloneFS, afUnix = 4183, 4303, 0x200, 1
	for _, arch := range []uint32{archMips, archMipsel} {
		prog := mustBuild(t, spec{arch: arch, allow: []uint32{4003, nrSocket, nrUnshare},
			rules: []flagRule{exactRule(nrUnshare, 0, cloneFS), exactRule(nrSocket, 0, afUnix)}, known: []numRange{{4000, 4440}}})
		ask := func(nr uint32, arg0 uint64) uint32 {
			ones := ^uint64(0)
			return run(t, prog, call{arch: arch, nr: nr, args: [seccompArgs]uint64{arg0, ones, ones, ones, ones, ones}})
		}
		for _, c := range []struct {
			nr   uint32
			arg  uint64
			want uint32
		}{
			{nrUnshare, cloneFS, seccompRetAllow},
			{nrUnshare, 0, retEPERM},
			{nrUnshare, 0x10000000, retEPERM},           // CLONE_NEWUSER
			{nrUnshare, cloneFS | 0x10000000, retEPERM}, // with the allowed flag beside it
			{nrUnshare, cloneFS | 0x40000000, retEPERM}, // CLONE_NEWNET
			{nrUnshare, cloneFS | 0x400, retEPERM},      // CLONE_FILES
			{nrUnshare, cloneFS | 1, retEPERM},
			{nrUnshare, cloneFS << 32, retEPERM}, // the value in the upper half only
			{nrUnshare, 0xffffffff, retEPERM},
			{nrSocket, afUnix, seccompRetAllow},
			{nrSocket, 0, retEPERM},
			{nrSocket, 2, retEPERM},  // AF_INET
			{nrSocket, 10, retEPERM}, // AF_INET6
			{nrSocket, 16, retEPERM}, // AF_NETLINK
			{nrSocket, 17, retEPERM}, // AF_PACKET
			{nrSocket, 3, retEPERM},  // the allowed bit and one more
			{nrSocket, afUnix << 32, retEPERM},
			{4003, 2, seccompRetAllow}, // read is not ruled, whatever its first argument is
		} {
			if got := ask(c.nr, c.arg); got != c.want {
				t.Errorf("arch %#x call %d with first argument %#x: %#x, want %#x", arch, c.nr, c.arg, got, c.want)
			}
		}
	}
	// What the rule is made of: every other bit denied, every bit of the value needed.
	if r := exactRule(7, 2, 0x200); r != (flagRule{nr: 7, arg: 2, deny: 0xfffffdff, need: 0x200}) {
		t.Fatalf("exactRule: %+v", r)
	}
}

// A rule without need bits only refuses: the fork is then allowed (what the filter did before
// the second round), so the EPERM above comes from the need bits and from nothing else.
func TestRuleWithoutNeed(t *testing.T) {
	const nrClone, sigchld = 4120, 18
	prog := mustBuild(t, spec{arch: archMips, allow: []uint32{4003},
		rules: []flagRule{{nr: nrClone, arg: 0, deny: cloneNewMask}}, known: []numRange{{4000, 4440}}})
	for flags, want := range map[uint64]uint32{sigchld: seccompRetAllow, 0: seccompRetAllow,
		goThreadFlags: seccompRetAllow, 0x10000000: retEPERM, 0x10000000 | goThreadFlags: retEPERM} {
		if got := run(t, prog, call{arch: archMips, nr: nrClone, args: [seccompArgs]uint64{flags}}); got != want {
			t.Errorf("clone(%#x): %#x, want %#x", flags, got, want)
		}
	}
	// the call after a rule is still decided by its own number
	if got := run(t, prog, call{arch: archMips, nr: 4003}); got != seccompRetAllow {
		t.Errorf("read after the rule: %#x", got)
	}
	if got := run(t, prog, call{arch: archMips, nr: 4004}); got != retEPERM {
		t.Errorf("write after the rule: %#x", got)
	}
}

// The offset of an argument's low half follows the byte order of the arch (brief 5.1).
func TestArgLow(t *testing.T) {
	for _, c := range []struct {
		arch uint32
		n    int
		want uint32
	}{{archMips, 0, 20}, {archMips, 5, 60}, {archMipsel, 0, 16}, {archMipsel, 5, 56}, {0xC000003E, 2, 32}} {
		if got := argLow(c.arch, c.n); got != c.want {
			t.Errorf("argLow(%#x, %d) = %d, want %d", c.arch, c.n, got, c.want)
		}
	}
}

// The default is EPERM, not allow and not kill (brief 5.4); ENOSYS is this arch's own number.
func TestDefaultIsEPERM(t *testing.T) {
	if defaultAction != 0x00050001 {
		t.Fatalf("default action %#x", defaultAction)
	}
	if noSysAction != 0x00050000|uint32(syscall.ENOSYS) || noSysAction == defaultAction {
		t.Fatalf("ENOSYS action %#x", noSysAction)
	}
}

func TestBuildLimits(t *testing.T) {
	bad := map[string]spec{
		"empty list":             {arch: archMips},
		"over BPF_MAXINSNS":      {arch: archMips, allow: make([]uint32, 2046)},
		"allowed and ENOSYS":     {arch: archMips, allow: []uint32{4003}, noSys: []uint32{4003}},
		"ruled and ENOSYS":       {arch: archMips, allow: []uint32{4003}, noSys: []uint32{4120}, rules: []flagRule{{4120, 0, 1, 0}}},
		"rule without a mask":    {arch: archMips, allow: []uint32{4003}, rules: []flagRule{{4120, 0, 0, 0}}},
		"rule on argument 6":     {arch: archMips, allow: []uint32{4003}, rules: []flagRule{{4120, 6, 1, 0}}},
		"two rules for one call": {arch: archMips, allow: []uint32{4003}, rules: []flagRule{{4120, 0, 1, 0}, {4120, 1, 1, 0}}},
		"need and deny overlap":  {arch: archMips, allow: []uint32{4003}, rules: []flagRule{{4120, 0, 3, 2}}},
		"ranges not ascending":   {arch: archMips, allow: []uint32{4003}, known: []numRange{{4010, 4020}, {4020, 4030}}},
		"range upside down":      {arch: archMips, allow: []uint32{4003}, known: []numRange{{4010, 4000}}},
	}
	for name, s := range bad {
		if _, err := build(s); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if p, err := build(spec{arch: archMips, allow: make([]uint32, 2045)}); err != nil || len(p) != bpfMaxInsns-1 {
		t.Errorf("largest program: %d, %v", len(p), err)
	}
	s := spec{arch: archMips, allow: []uint32{1, 2}, noSys: []uint32{3}, rules: []flagRule{{4, 0, 1, 2}}, known: []numRange{{0, 9}}}
	if p := mustBuild(t, s); len(p) != insnsHead+insnsRule+3*insnsEqual+insnsRange+insnsTail {
		t.Errorf("program of %d instructions", len(p))
	}
}

// struct sock_filter is 8 bytes; struct sock_fprog 8 on 32-bit and 16 on 64-bit (A3-R07).
func TestStructSizes(t *testing.T) {
	if s := unsafe.Sizeof(sockFilter{}); s != 8 {
		t.Errorf("sock_filter %d", s)
	}
	want := uintptr(8)
	if unsafe.Sizeof(uintptr(0)) == 8 {
		want = 16
	}
	if s := unsafe.Sizeof(sockFprog{}); s != want {
		t.Errorf("sock_fprog %d, want %d", s, want)
	}
	if o := unsafe.Offsetof(sockFprog{}.Filter); o != want/2 {
		t.Errorf("sock_fprog.filter at %d", o)
	}
}

// M-01: a rule of alternatives (altRule), in both byte orders: the call is allowed when every
// condition of one alternative holds (a masked condition ignores the bits outside its mask),
// refused with EPERM otherwise, and the calls after the rule are still decided by their numbers.
// Bad rules are refused by check.
func TestAltRule(t *testing.T) {
	const nr, other = 4183, 4003
	r := altRule{nr: nr, alts: [][]argCond{{equal(0, 1)}, {equal(0, 2), {arg: 1, mask: 0xff, value: 2}, equal(2, 1)}}}
	for _, arch := range []uint32{archMips, archMipsel} {
		prog := mustBuild(t, spec{arch: arch, allow: []uint32{other}, alts: []altRule{r}, known: []numRange{{4000, 4440}}})
		if len(prog) != insnsHead+r.insns()+insnsEqual+insnsRange+insnsTail {
			t.Fatalf("program of %d instructions", len(prog))
		}
		for _, c := range []struct {
			nr         uint32
			a0, a1, a2 uint64
			want       uint32
		}{
			{nr, 1, 9, 9, seccompRetAllow},
			{nr, 2, 2, 1, seccompRetAllow},
			{nr, 2, 0x8002, 1, seccompRetAllow}, // bits outside the mask do not decide
			{nr, 2, 3, 1, retEPERM},
			{nr, 2, 2, 0, retEPERM},
			{nr, 2, 2, 1 << 32, retEPERM}, // the value in the upper half only
			{nr, 3, 2, 1, retEPERM},
			{nr, 0, 0, 0, retEPERM},
			{other, 7, 7, 7, seccompRetAllow},
			{4004, 1, 0, 0, retEPERM},
		} {
			if got := run(t, prog, call{arch: arch, nr: c.nr, args: [seccompArgs]uint64{c.a0, c.a1, c.a2}}); got != c.want {
				t.Errorf("arch %#x call %d (%#x, %#x, %#x): %#x, want %#x", arch, c.nr, c.a0, c.a1, c.a2, got, c.want)
			}
		}
	}
	bad := map[string]spec{
		"no alternative":     {arch: archMips, allow: []uint32{other}, alts: []altRule{{nr: nr}}},
		"empty alternative":  {arch: archMips, allow: []uint32{other}, alts: []altRule{{nr: nr, alts: [][]argCond{{}}}}},
		"argument 6":         {arch: archMips, allow: []uint32{other}, alts: []altRule{{nr: nr, alts: [][]argCond{{equal(6, 1)}}}}},
		"value outside mask": {arch: archMips, allow: []uint32{other}, alts: []altRule{{nr: nr, alts: [][]argCond{{{arg: 0, mask: 1, value: 2}}}}}},
		"repeated":           {arch: archMips, allow: []uint32{other}, alts: []altRule{r, r}},
		"also a flag rule":   {arch: archMips, allow: []uint32{other}, alts: []altRule{r}, rules: []flagRule{exactRule(nr, 0, 1)}},
	}
	for name, s := range bad {
		if _, err := build(s); err == nil {
			t.Errorf("%s: built", name)
		}
	}
}
