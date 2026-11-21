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
	// answer is what the self-check call gets.
	answer syscall.Errno
}

func (f *fakeKernel) refusedCall() syscall.Errno {
	f.calls = append(f.calls, "self-check")
	return f.answer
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
	if o := Install(Off); o.State() != Disabled {
		t.Fatalf("Install(Off) = %s", o.State())
	}
}

// outcomeOf is what Install returns for a state of install: the one way, in this package
// only, to an Outcome that says anything but Disabled.
func outcomeOf(s State) Outcome { return Outcome{state: s} }

// A3-R10, B-R02, second check of RT-1043b1 finding 1: Require gives a proof for Installed and
// for nothing else. Every other state, the zero Outcome included, is ErrNotInstalled with the
// state in the text (the refusal line of nmbd is made from it), and the proof returned with
// the error is the zero value, which Check refuses. Planted: Require gives its proof for
// Unsupported too ("Require mints a proof although Install said unsupported").
func TestRequire(t *testing.T) {
	proof, err := Require(outcomeOf(Installed))
	if err != nil || proof != (Proof{state: Installed}) || proof.State() != Installed {
		t.Fatalf("Require(installed) = %+v, %v", proof, err)
	}
	if err := proof.check(&fakeKernel{answer: syscall.EPERM}); err != nil {
		t.Fatalf("the proof of an installed filter is refused: %v", err)
	}
	cases := []struct {
		o    Outcome
		text string
	}{
		{Outcome{}, "sandbox disabled: seccomp filter not installed"},
		{outcomeOf(Disabled), "sandbox disabled: seccomp filter not installed"},
		{outcomeOf(Unsupported), "sandbox unsupported: seccomp filter not installed"},
		{outcomeOf(Failed), "sandbox failed: seccomp filter not installed"},
		{outcomeOf(State(9)), "sandbox state(9): seccomp filter not installed"},
		{Install(Off), "sandbox disabled: seccomp filter not installed"},
	}
	for _, c := range cases {
		proof, err := Require(c.o)
		if !errors.Is(err, ErrNotInstalled) || err.Error() != c.text {
			t.Errorf("Require(%s) = %v, want %q", c.o.State(), err, c.text)
		}
		if proof != (Proof{}) {
			t.Errorf("Require(%s) gives the proof %+v with its error", c.o.State(), proof)
		}
		k := &fakeKernel{answer: syscall.EPERM}
		if err := proof.check(k); !errors.Is(err, ErrNotInstalled) || len(k.calls) != 0 {
			t.Errorf("Require(%s): its proof passes Check (%v) or the kernel was asked (%v)", c.o.State(), err, k.calls)
		}
	}
}

// Second check of RT-1043b1, finding 1: the zero Proof, which is all another package can
// write down, is refused by Check before the kernel is asked; so is a proof of any state but
// Installed (which only a change inside this package could make). A genuine proof is checked
// against the kernel: only the answer the filter gives to a call outside its list passes.
func TestProofCheck(t *testing.T) {
	for _, p := range []Proof{{}, *new(Proof), {state: Disabled}, {state: Unsupported}, {state: Failed}, {state: State(9)}} {
		k := &fakeKernel{answer: syscall.EPERM}
		if err := p.check(k); !errors.Is(err, ErrNotInstalled) || len(k.calls) != 0 {
			t.Errorf("proof %+v: Check = %v, kernel calls %v; want ErrNotInstalled and none", p, err, k.calls)
		}
	}
	genuine := Proof{state: Installed}
	for _, answer := range []syscall.Errno{0, syscall.EFAULT, syscall.ENOSYS, syscall.ENOENT, syscall.EACCES} {
		k := &fakeKernel{answer: answer}
		err := genuine.check(k)
		if !errors.Is(err, ErrNotEnforced) || err.Error() != "sandbox installed: seccomp filter not enforced" || len(k.calls) != 1 {
			t.Errorf("kernel answers %v to the self-check: Check = %v, calls %v", answer, err, k.calls)
		}
	}
	if err := genuine.check(&fakeKernel{answer: syscall.EPERM}); err != nil {
		t.Errorf("kernel answers EPERM: Check = %v", err)
	}
	// The exported Check on the zero value, with the real kernel behind it: refused, and the
	// kernel is not reached (the state is looked at first).
	if err := (Proof{}).Check(); !errors.Is(err, ErrNotInstalled) {
		t.Errorf("Proof{}.Check() = %v", err)
	}
}

// The self-check expects the answer of the filter's default action. If the default becomes a
// kill (brief RT-1043a3 5.4), the self-check call would end the daemon: Check must change in
// the same commit, and this test says so.
func TestSelfCheckExpectsTheDefaultAction(t *testing.T) {
	if defaultAction != seccompRetErrno|uint32(selfCheckAnswer) {
		t.Fatalf("defaultAction is %#x and the self-check expects errno %d: change Proof.Check with the default action", defaultAction, selfCheckAnswer)
	}
}

// A spec that cannot be built is Failed before the kernel is asked (fail closed).
func TestInstallBadSpec(t *testing.T) {
	k := fakeKernel{}
	if got := install(&k, spec{arch: 8, allow: []uint32{4003}, noSys: []uint32{4003}}); got != Failed || len(k.calls) != 0 {
		t.Fatalf("%s, calls %v", got, k.calls)
	}
}
