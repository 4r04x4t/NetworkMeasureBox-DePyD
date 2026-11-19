package sandbox

import (
	"errors"
	"syscall"
	"testing"
)

type fakeKernel struct {
	nnp     syscall.Errno
	tid     uintptr
	filter  syscall.Errno
	gotProg *sockFprog
	calls   []string
}

func (f *fakeKernel) noNewPrivs() syscall.Errno { f.calls = append(f.calls, "nnp"); return f.nnp }
func (f *fakeKernel) setFilter(p *sockFprog) (uintptr, syscall.Errno) {
	f.calls = append(f.calls, "filter")
	f.gotProg = p
	return f.tid, f.filter
}

// A3-R10: the three states of install, and no_new_privs strictly before the filter.
func TestInstallStates(t *testing.T) {
	cases := []struct {
		name string
		k    fakeKernel
		want State
	}{
		{"ok", fakeKernel{}, Installed},
		{"seccomp ENOSYS (qemu-user)", fakeKernel{filter: syscall.ENOSYS}, Unsupported},
		{"seccomp EINVAL", fakeKernel{filter: syscall.EINVAL}, Unsupported},
		{"prctl EINVAL", fakeKernel{nnp: syscall.EINVAL}, Unsupported},
		{"seccomp EACCES", fakeKernel{filter: syscall.EACCES}, Failed},
		{"prctl EPERM", fakeKernel{nnp: syscall.EPERM}, Failed},
		{"TSYNC thread id", fakeKernel{tid: 1234}, Failed},
	}
	for _, c := range cases {
		k := c.k
		if got := install(&k, spec{arch: 8, allow: []uint32{4003}}); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
		if k.calls[0] != "nnp" || (k.nnp == 0 && (len(k.calls) != 2 || k.gotProg.Len != 7)) {
			t.Errorf("%s: calls %v", c.name, k.calls)
		}
	}
}

func TestInstallOff(t *testing.T) {
	if s := Install(Off); s != Disabled {
		t.Fatalf("Install(Off) = %s", s)
	}
}

// A3-R10: Require refuses every state but Installed.
func TestRequire(t *testing.T) {
	if err := Require(Installed); err != nil {
		t.Fatal(err)
	}
	for _, s := range []State{Disabled, Unsupported, Failed, State(9)} {
		if err := Require(s); !errors.Is(err, ErrNotInstalled) {
			t.Errorf("Require(%s) = %v", s, err)
		}
	}
}

// A spec that cannot be built is Failed before the kernel is asked (fail closed).
func TestInstallBadSpec(t *testing.T) {
	k := fakeKernel{}
	if got := install(&k, spec{arch: 8, allow: []uint32{4003}, noSys: []uint32{4003}}); got != Failed || len(k.calls) != 0 {
		t.Fatalf("%s, calls %v", got, k.calls)
	}
}
