package kernrand

import (
	"bytes"
	"errors"
	"syscall"
	"testing"
)

// answer is one scripted answer of the fake kernel.
type answer struct {
	n     int
	errno syscall.Errno
}

// fakeKernel answers fill's calls from a script, writes 0xA5 into what it "fills" and counts
// the calls; a call beyond the script fails the test.
type fakeKernel struct {
	t       *testing.T
	script  []answer
	calls   int
	lengths []int
	flags   []uintptr
}

func (k *fakeKernel) read(p []byte, flags uintptr) (int, syscall.Errno) {
	k.t.Helper()
	if k.calls >= len(k.script) {
		k.t.Fatalf("call %d beyond the script", k.calls+1)
	}
	a := k.script[k.calls]
	k.calls++
	k.lengths = append(k.lengths, len(p))
	k.flags = append(k.flags, flags)
	for i := 0; i < a.n && i < len(p); i++ {
		p[i] = 0xA5
	}
	return a.n, a.errno
}

// An interrupted call is repeated and a short answer continued, until every byte is filled:
// each call asks only for what is still missing.
func TestFillRepeatsInterruptedAndShort(t *testing.T) {
	k := &fakeKernel{t: t, script: []answer{{0, syscall.EINTR}, {3, 0}, {0, syscall.EINTR}, {1, 0}, {4, 0}}}
	p := make([]byte, 8)
	if err := fill(p, k.read); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(p, bytes.Repeat([]byte{0xA5}, 8)) {
		t.Fatalf("buffer %x, want every byte filled", p)
	}
	want := []int{8, 8, 5, 5, 4}
	if len(k.lengths) != len(want) {
		t.Fatalf("calls %v, want %v", k.lengths, want)
	}
	for i := range want {
		if k.lengths[i] != want[i] {
			t.Fatalf("calls asked for %v bytes, want %v", k.lengths, want)
		}
	}
}

// Every call, also the repeated and the continued ones, asks with the flags value 0 and no
// other: 1 is GRND_NONBLOCK (an unseeded pool would answer EAGAIN instead of waiting), 2 is
// GRND_RANDOM, 4 is GRND_INSECURE (bytes of an unseeded pool). The numbers are written out
// here, not taken from the constant under test.
func TestFillAsksWithFlagsZero(t *testing.T) {
	k := &fakeKernel{t: t, script: []answer{{0, syscall.EINTR}, {3, 0}, {5, 0}}}
	if err := fill(make([]byte, 8), k.read); err != nil {
		t.Fatal(err)
	}
	if len(k.flags) != 3 {
		t.Fatalf("%d calls seen, want 3", len(k.flags))
	}
	for i, f := range k.flags {
		if f != 0 {
			t.Errorf("call %d asked with flags %#x, want 0", i+1, f)
		}
	}
}

// Fail closed: every error but EINTR ends the read at once with that error, and no second
// source is asked (the script has one answer; a further call fails the test).
func TestFillFailsClosed(t *testing.T) {
	for _, errno := range []syscall.Errno{syscall.ENOSYS, syscall.EPERM, syscall.EAGAIN, syscall.EFAULT, syscall.EINVAL} {
		k := &fakeKernel{t: t, script: []answer{{0, errno}}}
		err := fill(make([]byte, 8), k.read)
		if !errors.Is(err, errno) {
			t.Errorf("%v: got %v, want the error itself", errno, err)
		}
		if k.calls != 1 {
			t.Errorf("%v: %d calls, want 1", errno, k.calls)
		}
	}
}

// An error after a part was filled is still an error: half a random name is not a name.
func TestFillErrorAfterPart(t *testing.T) {
	k := &fakeKernel{t: t, script: []answer{{5, 0}, {0, syscall.EPERM}}}
	if err := fill(make([]byte, 8), k.read); !errors.Is(err, syscall.EPERM) {
		t.Fatalf("got %v, want EPERM", err)
	}
}

// An answer that cannot be right (no byte without an error, a negative count, more bytes than
// asked for) is an error, not a loop and not a filled buffer.
func TestFillImpossibleCount(t *testing.T) {
	for _, n := range []int{0, -1, 9} {
		k := &fakeKernel{t: t, script: []answer{{n, 0}}}
		if err := fill(make([]byte, 8), k.read); !errors.Is(err, errBadCount) {
			t.Errorf("count %d: got %v, want errBadCount", n, err)
		}
	}
}

// An empty buffer needs no call.
func TestFillEmpty(t *testing.T) {
	k := &fakeKernel{t: t}
	if err := fill(nil, k.read); err != nil || k.calls != 0 {
		t.Fatalf("err %v after %d calls, want nil and none", err, k.calls)
	}
}
