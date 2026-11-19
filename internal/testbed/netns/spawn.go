package netns

import (
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"nmb/internal/testbed/tier"
)

// ChildResult is what a child process of the bed did.
type ChildResult struct {
	Data     []byte // what the role returned (descriptor 3)
	Output   []byte // its stdout and stderr (go test -v output for a role)
	ExitCode int    // -1 when it ended by a signal or did not start
	Err      error  // it could not be started or waited for
}

// Passed reports a clean end.
func (r ChildResult) Passed() bool { return r.Err == nil && r.ExitCode == 0 }

// spawnSpec says how to start a child of the bed.
type spawnSpec struct {
	role    string
	node    *Node
	uid     *uint32
	uptime  time.Duration // > 0: a time namespace whose clocks start at this uptime
	nested  nesting       // namespaces of the child's own, nested in the bed's
	program string        // a program that is not ours (empty: the test binary)
	args    []string
	marker  string // a bed marker for the test binary instead of a role (TestMarkerAloneNotTrusted)
	forged  string // a role marker of its own for the role (TestMarkerAloneNotTrusted)
}

// AsUser runs the role as uid (and gid) uid of the bed, with no supplementary groups, in the
// bed's own namespace (F-04c T-IPC-2). The bed needs Users(n) with uid < n.
func (b *Bed) AsUser(uid uint32, role string) ChildResult {
	b.t.Helper()
	if uid == 0 || int64(uid) >= int64(b.Users()) { // 64-bit: no wrap of a large uid on a 32-bit CPU
		b.t.Fatalf("netns: AsUser(%d): the bed has users 0 to %d", uid, b.Users()-1)
	}
	return b.spawn(spawnSpec{role: role, node: b.main, uid: &uid})
}

// InTimeNS runs the role in a new time namespace whose CLOCK_MONOTONIC and CLOCK_BOOTTIME read
// uptime at its start (5.1.4): "30 s after boot" for a program, without root.
func (b *Bed) InTimeNS(uptime time.Duration, role string) ChildResult {
	b.t.Helper()
	if uptime <= 0 {
		b.t.Fatalf("netns: InTimeNS(%v): the uptime must be positive", uptime)
	}
	return b.spawn(spawnSpec{role: role, node: b.main, uptime: uptime})
}

// Child runs the role in a child process inside the node.
func (n *Node) Child(role string) ChildResult {
	n.bed.t.Helper()
	return n.bed.spawn(spawnSpec{role: role, node: n})
}

// Exec runs a program that is not ours inside the node (third-party engines, the ARM probes under
// binfmt, 5.4.4): by absolute path, with an argument list, never a shell. Its output goes to a
// file, so a process it leaves in the background cannot hold Exec up; such a process is ended
// with the bed, and the test fails (Bed.close).
func (n *Node) Exec(program string, args ...string) ChildResult {
	n.bed.t.Helper()
	if !filepath.IsAbs(program) {
		n.bed.t.Fatalf("netns: Exec(%q): an absolute path is required", program)
	}
	return n.bed.spawn(spawnSpec{node: n, program: program, args: args})
}

func (b *Bed) spawn(s spawnSpec) ChildResult {
	b.t.Helper()
	p, err := b.prepare(s)
	if err != nil {
		b.t.Fatalf("%v", err)
		return ChildResult{ExitCode: -1, Err: err}
	}
	defer p.cleanup()
	return b.startIn(s, p)
}

// prepared is a child ready to start.
type prepared struct {
	cmd        *exec.Cmd
	data       *os.File   // the read end of a role's data pipe; nil for the others
	childEnds  []*os.File // the bed's copies of the child's descriptors, closed once it started
	out        *os.File   // the child's stdout and stderr
	cleanupFns []func()
}

func (p *prepared) cleanup() {
	for i := len(p.cleanupFns) - 1; i >= 0; i-- {
		p.cleanupFns[i]()
	}
}

// prepare builds the child in a scratch folder of its own (its TMPDIR, owned by its uid), with its
// output in a file of the bed's scratch tmpfs and its working folder "/".
func (b *Bed) prepare(s spawnSpec) (*prepared, error) {
	tmp, err := b.scratchFolder(s.uid)
	if err != nil {
		return nil, err
	}
	p := &prepared{cleanupFns: []func(){func() { _ = os.RemoveAll(tmp) }}}
	if p.out, err = os.CreateTemp(scratchDir, "nmb-out-"); err != nil {
		p.cleanup()
		return nil, fmt.Errorf("netns: %w", err)
	}
	p.cleanupFns = append(p.cleanupFns, func() { _ = p.out.Close(); _ = os.Remove(p.out.Name()) })
	if s.program != "" {
		p.cmd = exec.Command(s.program, s.args...) // #nosec G204 -- an absolute program path and an argument list from the test
		p.cmd.Env = withEnv(childEnv(), envTmpdir, tmp)
	} else if err := b.testBinary(s, tmp, p); err != nil {
		p.cleanup()
		return nil, err
	}
	p.cmd.Dir = "/"
	p.cmd.Stdout, p.cmd.Stderr = p.out, p.out
	p.cmd.SysProcAttr = sysAttr(s, b.m)
	return p, nil
}

// testBinary is the test binary started through its descriptor 4 (a second user of the bed
// cannot walk the test's private folders, but may run the file), with descriptor 3 for the
// role's data, or, for a marker child, a pipe that holds the release byte a Users child waits for.
func (b *Bed) testBinary(s spawnSpec, tmp string, p *prepared) error {
	r, w, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("netns: %w", err)
	}
	p.cleanupFns = append(p.cleanupFns, func() { _, _ = r.Close(), w.Close() })
	fd3, key, value := w, envRole, roleMarker{Test: b.t.Name(), Role: s.role, Nested: s.nested.isRole(), Bed: b.m}.encode()
	if s.forged != "" {
		value = s.forged
	}
	if s.marker != "" {
		if _, err := w.Write([]byte("g")); err != nil {
			return fmt.Errorf("netns: %w", err)
		}
		fd3, key, value = r, envMarker, s.marker
	} else {
		p.data = r
	}
	exe, err := os.Open("/proc/self/exe")
	if err != nil {
		return fmt.Errorf("netns: opening the test binary: %w", err)
	}
	p.cleanupFns = append(p.cleanupFns, func() { _ = exe.Close() })
	p.cmd = exec.Command("/proc/self/fd/4", childArgs(b.t.Name())...) // #nosec G204 -- the test binary itself
	p.cmd.ExtraFiles = []*os.File{fd3, exe}
	p.childEnds = []*os.File{fd3, exe}
	if s.marker != "" {
		p.childEnds = []*os.File{w, exe} // the marker child's release byte is already written
	}
	p.cmd.Env = withEnv(childEnv(key+"="+value), envTmpdir, tmp)
	return nil
}

// sysAttr is how the child is cloned: Pdeathsig, its credential, and the namespaces of its own.
func sysAttr(s spawnSpec, m marker) *syscall.SysProcAttr {
	a := &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	if s.uid != nil {
		a.Credential = &syscall.Credential{Uid: *s.uid, Gid: *s.uid, Groups: []uint32{}}
	}
	if s.nested == ownMount {
		a.Cloneflags = unix.CLONE_NEWNS
		return a
	}
	if s.nested == notNested {
		return a
	}
	uid, gid := 0, 0
	if s.nested == nestedMappedBack {
		uid, gid = int(m.UID), int(m.GID)
	}
	a.Cloneflags = unix.CLONE_NEWUSER
	switch s.nested {
	case nestedOwnNet:
		a.Cloneflags |= unix.CLONE_NEWNET | unix.CLONE_NEWNS
	case nestedOwnMount:
		a.Cloneflags |= unix.CLONE_NEWNS
	}
	a.UidMappings = []syscall.SysProcIDMap{{ContainerID: uid, HostID: 0, Size: 1}}
	a.GidMappings = []syscall.SysProcIDMap{{ContainerID: gid, HostID: 0, Size: 1}}
	return a
}

// nesting is which namespaces of its own a child of the bed gets.
type nesting int

const (
	notNested        nesting = iota
	nestedMappedBack         // a user namespace; the caller's uid maps to the bed's 0, as F-00's offline wrapper maps it
	nestedRoot               // a user namespace; uid 0 maps to the bed's 0: full capabilities over its own namespace
	nestedOwnNet             // user (0 to the bed's 0), network and mount namespaces of its own
	nestedOwnMount           // user (0 to the bed's 0) and mount namespaces of its own, the bed's network namespace
	ownMount                 // only a mount namespace of its own (the bed's user and network namespaces)
)

// isRole reports a nested role, whose own map and network namespace differ from the bed's by
// design (roleFindings).
func (n nesting) isRole() bool { return n == nestedMappedBack || n == nestedRoot }

// scratchFolder makes a folder in the bed's scratch tmpfs, owned by the child's uid.
func (b *Bed) scratchFolder(uid *uint32) (string, error) {
	b.mu.Lock()
	b.scratch++
	dir := filepath.Join(scratchDir, fmt.Sprintf("nmb-child-%d", b.scratch))
	b.mu.Unlock()
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", fmt.Errorf("netns: %w", err)
	}
	if uid != nil {
		if err := os.Chown(dir, int(*uid), int(*uid)); err != nil {
			return "", fmt.Errorf("netns: %w", err)
		}
	}
	return dir, nil
}

// startIn starts the child from a locked thread that has joined the node (and, for a time
// namespace, made it), and waits on that same thread: the child's Pdeathsig belongs to it. A
// thread that has made a time namespace is never unlocked, so it ends with its goroutine.
func (b *Bed) startIn(s spawnSpec, p *prepared) ChildResult {
	done := make(chan ChildResult, 1)
	go func() {
		runtime.LockOSThread()
		if err := enterFor(s, b.main); err != nil {
			done <- ChildResult{ExitCode: -1, Err: err}
			return
		}
		res := b.runProcess(p)
		if s.uptime > 0 {
			done <- res // the thread keeps its time namespace for children: it must end
			return
		}
		if err := unix.Setns(b.main.fd, unix.CLONE_NEWNET); err != nil {
			res.Err = errors.Join(res.Err, err)
			done <- res
			return
		}
		runtime.UnlockOSThread()
		done <- res
	}()
	return <-done
}

// enterFor moves the locked thread into the child's node and makes its time namespace.
func enterFor(s spawnSpec, main *Node) error {
	if s.node != nil && s.node != main {
		if err := unix.Setns(s.node.fd, unix.CLONE_NEWNET); err != nil {
			return fmt.Errorf("netns: joining node %s: %w", s.node.name, err)
		}
	}
	if s.uptime > 0 {
		return newTimeNS(s.uptime)
	}
	return nil
}

// runProcess starts the child, reads a role's data, waits, and reads the output file. While it
// runs, the bed counts it as its own (Bed.close ends what is left).
func (b *Bed) runProcess(p *prepared) ChildResult {
	b.spawns.Add(1)
	defer b.spawns.Done()
	if err := p.cmd.Start(); err != nil {
		return ChildResult{ExitCode: -1, Err: fmt.Errorf("netns: starting the child: %w", err)}
	}
	b.track(p.cmd.Process.Pid, true)
	defer b.track(p.cmd.Process.Pid, false)
	for _, f := range p.childEnds {
		_ = f.Close() // the bed keeps only the read end of the data pipe
	}
	got := make(chan []byte, 1)
	go func() {
		if p.data == nil {
			got <- nil
			return
		}
		data, _ := io.ReadAll(io.LimitReader(p.data, maxOutput))
		got <- data
	}()
	err := p.cmd.Wait()
	res := ChildResult{Data: <-got, ExitCode: p.cmd.ProcessState.ExitCode()}
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) {
		res.Err = err
	}
	if _, serr := p.out.Seek(0, io.SeekStart); serr == nil {
		res.Output, _ = io.ReadAll(io.LimitReader(p.out, maxOutput))
	}
	return res
}

// newTimeNS makes a time namespace for the thread's future children whose monotonic and boot
// clocks read uptime (time_namespaces(7): the offsets are written to timens_offsets before the
// first process enters it; negative offsets are allowed).
func newTimeNS(uptime time.Duration) error {
	if err := unix.Unshare(unix.CLONE_NEWTIME); err != nil {
		return fmt.Errorf("netns: new time namespace: %w", err)
	}
	var mono, boot unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &mono); err != nil {
		return fmt.Errorf("netns: %w", err)
	}
	if err := unix.ClockGettime(unix.CLOCK_BOOTTIME, &boot); err != nil {
		return fmt.Errorf("netns: %w", err)
	}
	offset := func(now unix.Timespec) string {
		d := uptime - time.Duration(now.Nano())
		sec, nsec := int64(d/time.Second), int64(d%time.Second)
		if nsec < 0 {
			sec, nsec = sec-1, nsec+int64(time.Second)
		}
		return fmt.Sprintf("%d %d", sec, nsec)
	}
	text := "monotonic " + offset(mono) + "\nboottime " + offset(boot) + "\n"
	// The offsets belong to this thread's time namespace for children; /proc/<tid> gives the
	// thread's own entry (/proc/self would be the main thread's, and thread-self has no such file).
	f, err := os.OpenFile(fmt.Sprintf("/proc/%d/timens_offsets", unix.Gettid()), os.O_WRONLY, 0)
	if err != nil {
		return fmt.Errorf("netns: %w", err)
	}
	if _, err := f.WriteString(text); err != nil {
		_ = f.Close()
		return fmt.Errorf("netns: writing the time offsets: %w", err)
	}
	return f.Close()
}

// envArmProbes names the ARM builds of armprobe for run N-arm: a comma-separated list of
// absolute paths (5.4.4). Unset: the ARM test is "not run" with the knob's name.
const envArmProbes = "NMB_TESTBED_ARM_PROBES"

// ArmProbe is one ARM build of internal/testbed/netns/armprobe and its architecture.
type ArmProbe struct {
	Path string
	Arch string // arm64 or arm, from the ELF header
}

// ArmProbes returns the ARM probes of run N-arm; with the knob unset the test ends as not run.
// A set but bad value (a relative path, a file that is not an ARM executable) fails the test.
func (b *Bed) ArmProbes() []ArmProbe {
	b.t.Helper()
	v, ok := os.LookupEnv(envArmProbes)
	if !ok {
		tier.NotRun(b.t, tier.TierNetns, "-", tier.ReasonKnobUnset, envArmProbes+" unset (run N-arm builds the probes)")
		return nil
	}
	var out []ArmProbe
	for _, p := range strings.Split(v, ",") {
		arch, err := armArch(p)
		if err != nil {
			b.t.Fatalf("netns: %s: %v", envArmProbes, err)
			return nil
		}
		out = append(out, ArmProbe{Path: p, Arch: arch})
	}
	return out
}

// armArch checks that the file is an ARM ELF executable by its header (debug/elf).
func armArch(path string) (string, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", fmt.Errorf("%q is not a clean absolute path", path)
	}
	f, err := elf.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	switch f.Machine {
	case elf.EM_AARCH64:
		return "arm64", nil
	case elf.EM_ARM:
		return "arm", nil
	}
	return "", fmt.Errorf("%s is %v, not an ARM executable", path, f.Machine)
}
