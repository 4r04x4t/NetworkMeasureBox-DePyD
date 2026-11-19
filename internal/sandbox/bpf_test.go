package sandbox

import (
	"testing"
	"unsafe"
)

// run interprets the subset of classic BPF build emits over one (arch, nr) pair.
func run(t *testing.T, prog []sockFilter, arch, nr uint32) uint32 {
	t.Helper()
	var acc uint32
	for pc := 0; pc < len(prog); pc++ {
		in := prog[pc]
		switch in.Code {
		case bpfLdWAbs:
			switch in.K {
			case offsetArch:
				acc = arch
			case offsetNr:
				acc = nr
			default:
				t.Fatalf("load of offset %d", in.K)
			}
		case bpfJeqK:
			if acc == in.K {
				pc += int(in.Jt)
			} else {
				pc += int(in.Jf)
			}
		case bpfRetK:
			return in.K
		default:
			t.Fatalf("opcode %#x at %d", in.Code, pc)
		}
	}
	t.Fatal("program fell off its end")
	return 0
}

// A3-R07: a foreign arch is killed, listed numbers are allowed, the rest get EPERM.
func TestProgram(t *testing.T) {
	const arch = 8
	allow := []uint32{4003, 4004, 4192}
	prog, err := build(arch, allow, defaultAction)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		arch, nr, want uint32
	}{
		{arch, 4003, seccompRetAllow},
		{arch, 4004, seccompRetAllow},
		{arch, 4192, seccompRetAllow},
		{arch, 4002, seccompRetErrno | 1},
		{arch, 4005, seccompRetErrno | 1},
		{arch, 4191, seccompRetErrno | 1},
		{arch, 4193, seccompRetErrno | 1},
		{arch, 0, seccompRetErrno | 1},
		{0x40000008, 4003, seccompRetKillProcess}, // mipsel on a mips filter
		{0xC000003E, 4003, seccompRetKillProcess},
		{0, 4192, seccompRetKillProcess},
	}
	for _, c := range cases {
		if got := run(t, prog, c.arch, c.nr); got != c.want {
			t.Errorf("arch %#x nr %d: %#x, want %#x", c.arch, c.nr, got, c.want)
		}
	}
}

// The default is EPERM, not allow and not kill (brief 5.4).
func TestDefaultIsEPERM(t *testing.T) {
	if defaultAction != 0x00050001 {
		t.Fatalf("default action %#x", defaultAction)
	}
}

func TestBuildLimits(t *testing.T) {
	if _, err := build(8, nil, defaultAction); err == nil {
		t.Error("empty list accepted")
	}
	if _, err := build(8, make([]uint32, 2046), defaultAction); err == nil {
		t.Error("program over BPF_MAXINSNS accepted")
	}
	if p, err := build(8, make([]uint32, 2045), defaultAction); err != nil || len(p) != bpfMaxInsns-1 {
		t.Errorf("largest program: %d, %v", len(p), err)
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
