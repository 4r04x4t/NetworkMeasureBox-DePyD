package host

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
)

// Variables between a test and its re-executed child (5.2.6).
const (
	envRole  = "NMB_TESTBED_ROLE"
	envPoint = "NMB_TESTBED_POINTS"
)

// The descriptors of the point pipes in the child: ExtraFiles start at 3.
const (
	pointWriteFD = 3
	pointAckFD   = 4
)

// maxChildOutput caps what is kept of a child's stdout and stderr each.
const maxChildOutput = 1 << 20

// rolePattern is the form of a role: lower-case letters, digits and dashes.
const rolePattern = `^[a-z0-9][a-z0-9-]{0,63}$`

// Result is what a child process did.
type Result struct {
	Stdout   []byte
	Stderr   []byte
	ExitCode int    // -1 when the child ended by a signal
	Killed   bool   // the parent killed it at a KillAt point
	Point    string // the point at which it was killed
	Err      error  // the child could not be started or waited for
}

// Option changes how a child is started.
type Option func(*childConfig)

type childConfig struct {
	killAt string
	cred   *syscall.Credential
	tmp    string
	env    []string
}

// KillAt makes the parent kill the child with SIGKILL when the child reports this point with
// Point (F-04b T-SNAP-1: killed during a snapshot, at a named point, no timing guess).
func KillAt(point string) Option { return func(c *childConfig) { c.killAt = point } }

// AsUser starts the child as uid and gid with no supplementary groups (the privilege drop of
// the guest tests, 5.6.6). It needs the right to change ids; on the PC the start fails.
func AsUser(uid, gid uint32) Option {
	return func(c *childConfig) {
		c.cred = &syscall.Credential{Uid: uid, Gid: gid, Groups: []uint32{}}
	}
}

// WithTmp gives the child this folder as its inherited TMPDIR instead of a fresh one.
func WithTmp(dir string) Option { return func(c *childConfig) { c.tmp = dir } }

// WithEnv adds NAME=value entries to the child's environment.
func WithEnv(kv ...string) Option { return func(c *childConfig) { c.env = append(c.env, kv...) } }

// Child is a started child process of the test binary.
type Child struct {
	done   bool
	cmd    *exec.Cmd
	out    *capped
	errOut *capped
	points *pointPipes
	waited chan error // the result of cmd.Wait, from the goroutine that started the child
	res    Result
}

// ReExec runs fn in a child process: the test binary re-executed with -test.run for exactly this
// test and a role variable (F-04a T-02, F-04d fakesup). Inside the child, ReExec with the
// child's role runs fn and ends the child's test there; ReExec with any other role returns an
// empty Result at once. So the parent's assertions belong after its last ReExec.
func ReExec(t testing.TB, role string, fn func(testing.TB), opts ...Option) Result {
	t.Helper()
	return Start(t, role, fn, opts...).Wait()
}

// Start is ReExec without waiting: several children can run at once.
func Start(t testing.TB, role string, fn func(testing.TB), opts ...Option) *Child {
	t.Helper()
	if !regexp.MustCompile(rolePattern).MatchString(role) {
		t.Fatalf("host.ReExec: role %q is not of the form %s", role, rolePattern)
		return &Child{done: true}
	}
	if cur, ok := os.LookupEnv(envRole); ok {
		if cur == roleValue(t, role) {
			fn(t)
			t.SkipNow() // the child's test ends here; its result is its exit status
		}
		return &Child{done: true}
	}
	cfg := childConfig{}
	for _, o := range opts {
		o(&cfg)
	}
	c, err := startChild(t, role, cfg)
	if err != nil {
		return &Child{done: true, res: Result{ExitCode: -1, Err: err}}
	}
	return c
}

// InChild reports whether this process is a re-executed child.
func InChild() bool {
	_, ok := os.LookupEnv(envRole)
	return ok
}

func roleValue(t testing.TB, role string) string { return role + ":" + t.Name() }

// runPattern selects exactly this test (and subtest) with -test.run.
func runPattern(name string) string {
	parts := strings.Split(name, "/")
	for i, p := range parts {
		parts[i] = "^" + regexp.QuoteMeta(p) + "$"
	}
	return strings.Join(parts, "/")
}

func startChild(t testing.TB, role string, cfg childConfig) (*Child, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("host.ReExec: finding the test binary: %w", err)
	}
	tmp := cfg.tmp
	if tmp == "" {
		tmp = filepath.Join(t.TempDir(), "c")
		if err := os.Mkdir(tmp, 0o700); err != nil {
			return nil, fmt.Errorf("host.ReExec: %w", err)
		}
	}
	args := []string{"-test.run=" + runPattern(t.Name()), "-test.count=1"}
	cmd := exec.Command(exe, args...) // #nosec G204 -- the test binary itself, re-executed with fixed test flags
	cmd.Env = childEnv(roleValue(t, role), tmp, cfg.env)
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL, Credential: cfg.cred}
	c := &Child{cmd: cmd, out: &capped{}, errOut: &capped{}, waited: make(chan error, 1)}
	cmd.Stdout, cmd.Stderr = c.out, c.errOut
	if c.points, err = newPointPipes(cmd); err != nil {
		return nil, err
	}
	started := make(chan error, 1)
	go c.keep(started)
	if err := <-started; err != nil {
		c.points.closeAll()
		return nil, fmt.Errorf("host.ReExec: starting the child: %w", err)
	}
	c.points.closeChildEnds()
	go c.points.serve(cfg.killAt, cmd.Process)
	return c, nil
}

// keep starts the child on a goroutine locked to its OS thread and waits for it there. The
// parent-death signal (Pdeathsig) is sent when the thread that started the child ends, not the
// process (prctl(2) PR_SET_PDEATHSIG), and Go ends a thread whose locked goroutine returns: an
// unlocked start could have its child killed when another goroutine locks that thread later.
func (c *Child) keep(started chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := c.cmd.Start(); err != nil {
		started <- err
		return
	}
	started <- nil
	c.waited <- c.cmd.Wait()
}

// childEnv is the parent's environment without the test bed's own variables, plus the role,
// the child's TMPDIR and the extra entries.
func childEnv(role, tmp string, extra []string) []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if k == envRole || k == envPoint || k == envTmp {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, envRole+"="+role, envPoint+"=1", envTmp+"="+tmp)
	return append(env, extra...)
}

// Wait waits for the child and returns what it did.
func (c *Child) Wait() Result {
	if c.done {
		return c.res
	}
	c.done = true
	err := <-c.waited
	c.points.wait()
	c.res.Stdout, c.res.Stderr = c.out.bytes(), c.errOut.bytes()
	c.res.ExitCode = c.cmd.ProcessState.ExitCode()
	c.res.Killed, c.res.Point = c.points.killed()
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) {
		c.res.Err = err
	}
	return c.res
}

// Point reports a named point from inside a child and waits until the parent lets it go on. A
// parent that kills at this point never lets it go on. Outside a child it does nothing.
func Point(name string) {
	if _, ok := os.LookupEnv(envPoint); !ok || strings.ContainsAny(name, "\n") {
		return
	}
	if _, err := syscall.Write(pointWriteFD, []byte(name+"\n")); err != nil {
		return
	}
	var ack [1]byte
	_, _ = syscall.Read(pointAckFD, ack[:])
}

// pointPipes carries points from the child and acknowledgements back.
type pointPipes struct {
	fromChild, childW *os.File
	childR, toChild   *os.File
	mu                sync.Mutex
	wasKilled         bool
	at                string
	finished          chan struct{}
}

func newPointPipes(cmd *exec.Cmd) (*pointPipes, error) {
	r1, w1, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("host.ReExec: point pipe: %w", err)
	}
	r2, w2, err := os.Pipe()
	if err != nil {
		_ = r1.Close()
		_ = w1.Close()
		return nil, fmt.Errorf("host.ReExec: ack pipe: %w", err)
	}
	cmd.ExtraFiles = []*os.File{w1, r2} // fd 3 and fd 4 in the child
	return &pointPipes{fromChild: r1, childW: w1, childR: r2, toChild: w2, finished: make(chan struct{})}, nil
}

func (p *pointPipes) closeChildEnds() {
	_ = p.childW.Close()
	_ = p.childR.Close()
}

func (p *pointPipes) closeAll() {
	p.closeChildEnds()
	_ = p.fromChild.Close()
	_ = p.toChild.Close()
	close(p.finished)
}

func (p *pointPipes) serve(killAt string, proc *os.Process) {
	defer close(p.finished)
	defer func() { _ = p.toChild.Close() }()
	defer func() { _ = p.fromChild.Close() }()
	sc := bufio.NewScanner(p.fromChild)
	for sc.Scan() {
		name := sc.Text()
		if killAt != "" && name == killAt {
			p.mu.Lock()
			p.wasKilled, p.at = true, name
			p.mu.Unlock()
			_ = proc.Kill()
			return
		}
		if _, err := p.toChild.Write([]byte{1}); err != nil {
			return
		}
	}
}

func (p *pointPipes) wait() { <-p.finished }

func (p *pointPipes) killed() (bool, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.wasKilled, p.at
}

// capped keeps at most maxChildOutput bytes and drops the rest.
type capped struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (c *capped) Write(b []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if room := maxChildOutput - c.buf.Len(); room > 0 {
		if len(b) > room {
			c.buf.Write(b[:room])
		} else {
			c.buf.Write(b)
		}
	}
	return len(b), nil
}

func (c *capped) bytes() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return bytes.Clone(c.buf.Bytes())
}

// ExitText is a short description of a result for test messages.
func (r Result) ExitText() string {
	s := "exit " + strconv.Itoa(r.ExitCode)
	if r.Killed {
		s += " (killed at " + r.Point + ")"
	}
	if r.Err != nil {
		s += " (" + r.Err.Error() + ")"
	}
	return s
}
