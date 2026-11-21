// Package sandbox installs nmbd's own seccomp filter (package RT-1043a3-2, brief RT-1043a3 section 5).
//
// procd's seccomp support works through LD_PRELOAD and so never reaches a static Go binary; nmbd
// therefore sets no_new_privs and installs a seccomp filter itself, on every thread at once
// (SECCOMP_FILTER_FLAG_TSYNC), as the first thing main does. The filter kills a foreign
// architecture, allows the listed system calls, allows clone only for a new thread
// (CLONE_THREAD set, no namespace flag: a fork through clone gets EPERM),
// answers a number the kernel's table does not have (and clone3) with ENOSYS so that the
// caller's fallback runs, and every other call with EPERM (defaultAction). It uses the plain
// syscall package: no cgo, no golang.org/x/sys.
package sandbox

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"unsafe"
)

// Kernel constants (linux/seccomp.h, linux/prctl.h, linux/filter.h; brief 5.1).
const (
	prSetNoNewPrivs       = 38
	seccompSetModeFilter  = 1
	seccompFlagTSYNC      = 1
	seccompRetKillProcess = 0x80000000
	seccompRetErrno       = 0x00050000
	seccompRetAllow       = 0x7fff0000
	// offsets in struct seccomp_data: nr (int) at 0, arch (__u32) at 4, args (6 x __u64) from
	// 16; host byte order, so a BPF word load needs no swap on big-endian (brief 5.1). The
	// halves of one argument are picked by argLow.
	offsetNr   = 0
	offsetArch = 4
	offsetArgs = 16
)

// cloneNewMask is every flag of clone(2) that makes a namespace (linux/sched.h): NEWTIME,
// NEWNS, NEWCGROUP, NEWUTS, NEWIPC, NEWUSER, NEWPID, NEWNET. clone() takes its flags as one
// 32-bit value (the kernel drops the upper half), so the low word is the whole of them.
// CLONE_NEWTIME (0x80) lies in the exit-signal byte there and means nothing to clone();
// it is refused all the same, and no caller sets that bit.
const cloneNewMask = 0x00000080 | 0x00020000 | 0x02000000 | 0x04000000 | 0x08000000 |
	0x10000000 | 0x20000000 | 0x40000000

// cloneThread is CLONE_THREAD (linux/sched.h). The Go runtime's thread creation always sets it
// (cloneFlags in runtime/os_linux.go); a clone without it makes a new process, which nmbd
// never does (second narrow round, finding 3).
const cloneThread = 0x00010000

// defaultAction is what every call outside the list gets: EPERM, not a kill, until the
// criteria of brief 5.4 hold. Switching to kill is this one constant and the tests.
const defaultAction = seccompRetErrno | uint32(syscall.EPERM)

// noSysAction is the answer for a number the kernel itself does not have, and for the calls
// of spec.noSys: ENOSYS is what Go's runtime and syscall package test for before they fall
// back to an older call; EPERM there would end the fallback.
const noSysAction = seccompRetErrno | uint32(syscall.ENOSYS)

// Mode says whether the build wants the filter at all (only the router profile does, A3-R11).
type Mode int

// The two modes.
const (
	Off Mode = iota
	On
)

// State is the result of Install. States are data, never text shown to a user.
type State int

// The states of Install (brief 5.2).
const (
	// Disabled: the profile did not ask for the filter (Mode Off).
	Disabled State = iota
	// Installed: no_new_privs is set and the filter is on every thread.
	Installed
	// Unsupported: the kernel or the emulator answered ENOSYS or EINVAL, or this
	// architecture has no allow list.
	Unsupported
	// Failed: any other answer, including a thread that could not be synchronised.
	Failed
)

func (s State) String() string {
	switch s {
	case Disabled:
		return "disabled"
	case Installed:
		return "installed"
	case Unsupported:
		return "unsupported"
	case Failed:
		return "failed"
	}
	return fmt.Sprintf("state(%d)", int(s))
}

// ErrNotInstalled is returned by Require and by Proof.Check when the filter was not installed.
var ErrNotInstalled = errors.New("seccomp filter not installed")

// ErrNotEnforced is returned by Proof.Check when Install reported the filter installed and the
// kernel does not refuse the call the filter must refuse.
var ErrNotEnforced = errors.New("seccomp filter not enforced")

// Outcome is what Install did. Only Install makes one that says anything but Disabled: the
// type has no exported field and no constructor, so the zero value (Disabled) is all another
// package can write down. That is what keeps a caller from handing Require a state of its own
// choice (second check of RT-1043b1, finding 1).
type Outcome struct{ state State }

// State is the state Install reported; it is data for a log line, not a permission.
func (o Outcome) State() State { return o.state }

// Proof says that Install put the filter on every thread of this process. Only Require makes
// a valid one, and only from an Outcome of Install that says Installed. It has no exported
// field and no constructor: the zero value, which is all another package can write down, is
// refused by Check. The router daemon's body takes a Proof and checks it first
// (routerd.Run), so no flag, variable or new package can reach the body without the filter.
// A copy is as good as the original: the filter belongs to the process, not to the value.
type Proof struct{ state State }

// State is the state the proof was made from: Installed, or Disabled for the zero value.
func (p Proof) State() State { return p.state }

// Require refuses to go on unless the filter is installed, and gives the proof of it.
// RT-1043b's --daemon calls it first.
func Require(o Outcome) (Proof, error) {
	if o.state == Installed {
		return Proof{state: Installed}, nil
	}
	return Proof{}, fmt.Errorf("sandbox %s: %w", o.state, ErrNotInstalled)
}

// selfCheckAnswer is what the kernel must answer to the self-check call while the filter is
// on: the filter's default action for a call outside the list. It is EPERM because
// defaultAction is; if defaultAction becomes a kill (brief RT-1043a3 5.4) the self-check call
// would end the process, and Check must change in the same commit (a test holds the two together).
const selfCheckAnswer = syscall.EPERM

// Check is the first statement of the daemon body. It refuses the zero value, and then asks
// the kernel once: execve with a null path is a call the filter never allows (brief RT-1043b
// 5.4), so with the filter on it is answered EPERM before the kernel looks at the path, and
// without any filter the kernel answers EFAULT (seen on linux/amd64 and under
// qemu-mips-static) and starts nothing. Any answer but EPERM is ErrNotEnforced. This is a
// cheap cross-check of Install's own answer, not the proof that every thread is filtered:
// that is the guest step system:daemon-start (Seccomp: 2 on every thread).
func (p Proof) Check() error { return p.check(realKernel{}) }

func (p Proof) check(k kernel) error {
	if p.state != Installed {
		return fmt.Errorf("sandbox %s: %w", p.state, ErrNotInstalled)
	}
	if e := k.refusedCall(); e != selfCheckAnswer {
		return fmt.Errorf("sandbox %s: %w", p.state, ErrNotEnforced)
	}
	return nil
}

// sockFilter is struct sock_filter (8 bytes on every architecture).
type sockFilter struct {
	Code uint16
	Jt   uint8
	Jf   uint8
	K    uint32
}

// sockFprog is struct sock_fprog: an unsigned short and a pointer; Go's alignment gives the
// same padding as C (8 bytes on 32-bit, 16 on 64-bit; checked by a test).
type sockFprog struct {
	Len    uint16
	Filter *sockFilter
}

// kernel is the part of the system Install talks to; tests replace it.
type kernel interface {
	noNewPrivs() syscall.Errno
	setFilter(prog *sockFprog) (uintptr, syscall.Errno)
	// refusedCall issues the self-check call of Proof.Check and gives the kernel's answer.
	refusedCall() syscall.Errno
}

// Install installs the filter of this architecture when mode is On.
func Install(mode Mode) Outcome {
	if mode != On {
		return Outcome{state: Disabled}
	}
	s := filterSpec()
	if len(s.allow) == 0 {
		return Outcome{state: Unsupported}
	}
	return Outcome{state: install(realKernel{}, s)}
}

// install builds the program and installs it on one locked OS thread.
func install(k kernel, s spec) State {
	prog, err := build(s)
	if err != nil || len(prog) > bpfMaxInsns {
		return Failed
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if e := k.noNewPrivs(); e != 0 {
		return classify(e)
	}
	fprog := &sockFprog{Len: uint16(len(prog)), Filter: &prog[0]} // #nosec G115 -- len(prog) <= bpfMaxInsns (4096), checked above
	tid, e := k.setFilter(fprog)
	runtime.KeepAlive(prog)
	if e != 0 {
		return classify(e)
	}
	if tid != 0 {
		return Failed // the id of a thread TSYNC could not put on the filter
	}
	return Installed
}

func classify(e syscall.Errno) State {
	if e == syscall.ENOSYS || e == syscall.EINVAL {
		return Unsupported
	}
	return Failed
}

type realKernel struct{}

func (realKernel) noNewPrivs() syscall.Errno {
	_, _, e := syscall.RawSyscall6(syscall.SYS_PRCTL, prSetNoNewPrivs, 1, 0, 0, 0, 0)
	return e
}

func (realKernel) setFilter(prog *sockFprog) (uintptr, syscall.Errno) {
	// The kernel reads the sock_fprog during the call only; prog stays referenced by the caller.
	r, _, e := syscall.RawSyscall(sysSeccomp, seccompSetModeFilter, seccompFlagTSYNC, uintptr(unsafe.Pointer(prog))) // #nosec G103 -- seccomp(2) takes a pointer to struct sock_fprog
	return r, e
}

// refusedCall is execve(NULL, NULL, NULL): see Proof.Check. It can start nothing: without a
// filter the kernel fails it on the null path.
func (realKernel) refusedCall() syscall.Errno {
	_, _, e := syscall.RawSyscall(syscall.SYS_EXECVE, 0, 0, 0)
	return e
}
