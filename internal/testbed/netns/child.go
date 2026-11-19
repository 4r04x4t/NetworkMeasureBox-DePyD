package netns

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// syncFD is the descriptor on which an unmapped Users child waits for its maps (ExtraFiles[0]).
const syncFD = 3

// runChild is the bed's side: check the namespaces, wait for the maps (Users), re-execute once
// more (Users), check the maps, build the bed and run the test's function in it.
func runChild(t testing.TB, cfg config, value string, fn func(*Bed)) {
	t.Helper()
	m, err := parseMarker(value)
	if err != nil {
		t.Fatalf("netns: refused: %v", err)
		return
	}
	if m.Test != t.Name() {
		t.Fatalf("netns: refused: the marker is for %s, this is %s", m.Test, t.Name())
		return
	}
	if f := nsFindings(m, realProc{}); len(f) > 0 {
		t.Fatalf("netns: refused before any change: %s", strings.Join(f, ", "))
		return
	}
	if m.Stage == 1 {
		stageOne(t, m)
		return
	}
	if m.Stage == 2 {
		// The thread keeps the parent-death signal set on it below for the bed's whole life.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if err := keepParentDeath(); err != nil {
			t.Fatalf("netns: refused: %v", err)
			return
		}
	}
	if m.Opts != cfg.key() {
		t.Fatalf("netns: refused: the marker's options %s are not this test's %s", m.Opts, cfg.key())
		return
	}
	if f := mapFindings(m, realProc{}); len(f) > 0 {
		t.Fatalf("netns: refused before any change: %s", strings.Join(f, ", "))
		return
	}
	b, err := newBed(t, cfg, m)
	if err != nil {
		t.Fatalf("netns: making the bed: %v", err)
		return
	}
	defer b.close()
	runInBed(t, b, fn)
}

// runInBed calls the test's function in its bed and, when it returned, prints the bed's line,
// without which the parent does not take the child's pass (reportPassed).
func runInBed(t testing.TB, b *Bed, fn func(*Bed)) {
	t.Helper()
	fn(b)
	t.Logf("%s test=%s", markBedRan, t.Name())
}

// stageOne waits until the parent has written the maps, checks them, notes the effective
// capabilities (empty: the kernel computed them at an execve as an unmapped uid,
// user_namespaces(7)) and re-executes the test binary, now as the mapped uid 0, which gets the
// full set (5.4.1 point 1, brief 8.4).
func stageOne(t testing.TB, m marker) {
	t.Helper()
	// Descriptor 3 stays open across the second execve: the parent holds its write end for the
	// bed's whole life, so stage 2 can tell whether the parent still lives (keepParentDeath).
	var b [1]byte
	n, err := readRetry(syncFD, b[:])
	if err != nil || n != 1 || b[0] != 'g' {
		t.Fatalf("netns: the parent did not release the bed (%v)", err)
		return
	}
	if f := mapFindings(m, realProc{}); len(f) > 0 {
		t.Fatalf("netns: refused after the maps were written: %s", strings.Join(f, ", "))
		return
	}
	capEff, err := readCapEff()
	if err != nil {
		t.Fatalf("%v", err)
		return
	}
	m.Stage, m.Cap1 = 2, capEff
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("netns: %v", err)
		return
	}
	env := withEnv(withEnv(os.Environ(), envMarker, m.encode()), envTmpdir, m.Tmp)
	err = syscall.Exec(exe, os.Args, env) // #nosec G204 G702 -- the test binary itself with its own arguments; the environment is its own plus the checked marker
	t.Fatalf("netns: the second execve failed: %v", err)
}

// readRetry is read(2) on a descriptor that is not a Go *os.File (whose finalizer would close
// it), again after EINTR.
func readRetry(fd int, b []byte) (int, error) {
	for {
		n, err := unix.Read(fd, b)
		if !errors.Is(err, unix.EINTR) {
			return n, err
		}
	}
}

// keepParentDeath sets the bed's parent-death signal again after the second execve of a Users
// bed, and then checks that the parent still lives. The kernel cleared the signal at that execve:
// it grew the permitted capabilities from empty to full, and commit_creds clears pdeath_signal
// when the new capabilities are not a subset of the old (prctl(2) PR_SET_PDEATHSIG: cleared on
// credential changes; kernel/cred.c). Without it a Users bed, the init of its PID namespace,
// outlives a test process that is killed or times out, with everything in its namespaces. The
// signal belongs to the calling thread (current->pdeath_signal), which the caller keeps locked;
// it goes to this process when the thread that started it ends, which is the parent's locked
// thread (startBed). A parent that ended before the prctl sends nothing (prctl(2)), and getppid
// is 0 for a PID namespace's init (pid_namespaces(7)), so the check is descriptor 3: the read end
// of the release pipe, whose only write end the parent holds until the bed ends (startUsers).
// The release byte was read in stage 1, so any event on it (data, hang-up, a closed descriptor)
// means the parent is not the one that released this bed, or is gone.
func keepParentDeath() error {
	if err := unix.Prctl(unix.PR_SET_PDEATHSIG, uintptr(unix.SIGKILL), 0, 0, 0); err != nil {
		return fmt.Errorf("netns: setting the parent-death signal again: %w", err)
	}
	err := parentHolds(syncFD)
	_ = unix.Close(syncFD)
	return err
}

// parentHolds reports nil when fd is a pipe read end with nothing to read and a writer, without
// waiting (poll(2) with a zero timeout); else FindParentGone with what poll saw.
func parentHolds(fd int32) error {
	fds := []unix.PollFd{{Fd: fd, Events: unix.POLLIN}}
	for {
		n, err := unix.Poll(fds, 0)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return fmt.Errorf("netns: polling descriptor %d: %w", fd, err)
		}
		if n != 0 {
			return fmt.Errorf("%s: descriptor %d has events %#x", FindParentGone, fd, fds[0].Revents)
		}
		return nil
	}
}

// readCapEff reads the CapEff line of /proc/self/status (hex, as the kernel writes it).
func readCapEff() (string, error) {
	b, err := os.ReadFile(procSelfStatusPath)
	if err != nil {
		return "", fmt.Errorf("netns: %w", err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "CapEff:"); ok {
			return strings.TrimSpace(v), nil
		}
	}
	return "", fmt.Errorf("netns: no CapEff in %s", procSelfStatusPath)
}

// runRole is a role child's side: check that it runs inside the bed, then run the role and hand
// its data to the bed on descriptor 3.
func runRole(t testing.TB, cfg config, value string) {
	t.Helper()
	r, err := parseRoleMarker(value)
	if err != nil {
		t.Fatalf("netns: refused: %v", err)
		return
	}
	fn, ok := cfg.roles[r.Role]
	if r.Test != t.Name() || !ok {
		t.Fatalf("netns: refused: role %q of %s in %s", r.Role, r.Test, t.Name())
		return
	}
	if f := roleFindings(r, realProc{}); len(f) > 0 {
		t.Fatalf("netns: the role %s refused to run outside its bed: %s", r.Role, strings.Join(f, ", "))
		return
	}
	// Descriptor 3 is inherited without close-on-exec; a process the role starts must not keep
	// the bed's data pipe open after the role ends.
	unix.CloseOnExec(syncFD)
	data := fn(t)
	out := os.NewFile(syncFD, "netns-role-data")
	defer func() { _ = out.Close() }()
	if _, err := out.Write(data); err != nil {
		t.Errorf("netns: handing the role's data to the bed: %v", err)
	}
}
