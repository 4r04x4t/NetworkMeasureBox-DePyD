package netns

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// Processes left under a bed (brief F-06 5.4.7: each namespace is removed when its test ends).
// The bed's process is the init of its own PID namespace (bedCloneflags), so a program that
// detaches from the child the bed started (a daemon's fork and exit) becomes the bed's child; when
// the bed ends normally it kills every process still under it, reaps them, and the test fails
// with their list. When the bed ends any other way, the kernel kills what is left in its PID
// namespace (pid_namespaces(7)).

// maxEndRounds bounds the rounds of killing: a killed process's own children come up a round later.
const maxEndRounds = 32

// proc is one child process as /proc/<pid>/stat gives it.
type proc struct {
	PID   int
	Comm  string
	State byte
}

func (p proc) String() string { return fmt.Sprintf("%d (%s)", p.PID, p.Comm) }

// children lists this process's children: from every thread's /proc/self/task/<tid>/children
// (CONFIG_PROC_CHILDREN), or, on a kernel without them, by the parent field of every
// /proc/<pid>/stat.
func children() ([]proc, error) {
	pids, err := childPIDs()
	if errors.Is(err, fs.ErrNotExist) {
		pids, err = childPIDsByScan()
	}
	if err != nil {
		return nil, err
	}
	var out []proc
	for _, pid := range pids {
		if p, err := readStat(pid); err == nil {
			out = append(out, p)
		}
	}
	return out, nil
}

func childPIDs() ([]int, error) {
	tasks, err := os.ReadDir("/proc/self/task")
	if err != nil {
		return nil, fmt.Errorf("netns: %w", err)
	}
	var out []int
	for _, t := range tasks {
		b, err := os.ReadFile(filepath.Join("/proc/self/task", t.Name(), "children"))
		if err != nil {
			return nil, err
		}
		for _, f := range strings.Fields(string(b)) {
			if pid, err := strconv.Atoi(f); err == nil && pid > 0 {
				out = append(out, pid)
			}
		}
	}
	return out, nil
}

func childPIDsByScan() ([]int, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, fmt.Errorf("netns: %w", err)
	}
	self := os.Getpid()
	var out []int
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		if ppid, err := readPPID(pid); err == nil && ppid == self {
			out = append(out, pid)
		}
	}
	return out, nil
}

// statFields reads /proc/<pid>/stat: the command in parentheses, then the fields after it.
func statFields(pid int) (string, []string, error) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return "", nil, err
	}
	s := string(b)
	open, closing := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
	if open < 0 || closing < open {
		return "", nil, fmt.Errorf("netns: /proc/%d/stat is malformed", pid)
	}
	rest := strings.Fields(s[closing+1:])
	if len(rest) < 2 {
		return "", nil, fmt.Errorf("netns: /proc/%d/stat is short", pid)
	}
	return s[open+1 : closing], rest, nil
}

func readStat(pid int) (proc, error) {
	comm, rest, err := statFields(pid)
	if err != nil {
		return proc{}, err
	}
	return proc{PID: pid, Comm: comm, State: rest[0][0]}, nil
}

func readPPID(pid int) (int, error) {
	_, rest, err := statFields(pid)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(rest[1])
}

// reaper is what endProcesses needs to know of the process it cleans up.
type reaper struct {
	selects     func(proc) bool // which children are left-overs to end
	waitedByOwn func(int) bool  // children whose own Wait reaps them (the bed's running spawns)
	waitOwn     func()          // waits until those Waits have returned
}

// endProcesses kills the selected live children, lets their own Waits or this function reap
// them, and repeats for the children re-parented meanwhile; it returns what it ended.
func endProcesses(r reaper) ([]proc, error) {
	var ended []proc
	for range maxEndRounds {
		kids, err := children()
		if err != nil {
			return ended, err
		}
		var live []proc
		for _, k := range kids {
			if !r.selects(k) {
				continue
			}
			if k.State != 'Z' {
				_ = unix.Kill(k.PID, unix.SIGKILL)
				live = append(live, k)
			}
			if !r.waitedByOwn(k.PID) {
				var ws unix.WaitStatus
				_, _ = unix.Wait4(k.PID, &ws, 0, nil)
			}
		}
		if len(live) == 0 {
			return ended, nil
		}
		ended = append(ended, live...)
		r.waitOwn()
	}
	return ended, fmt.Errorf("netns: processes kept appearing under the bed after %d rounds", maxEndRounds)
}

// track notes a child the bed started and waits for itself.
func (b *Bed) track(pid int, running bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if running {
		b.running[pid] = true
	} else {
		delete(b.running, pid)
	}
}

func (b *Bed) isRunning(pid int) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.running[pid]
}

// endLeftovers ends every process still under the bed.
func (b *Bed) endLeftovers() ([]proc, error) {
	return endProcesses(reaper{
		selects:     func(proc) bool { return true },
		waitedByOwn: b.isRunning,
		waitOwn:     b.spawns.Wait,
	})
}

// procList is a short text of processes for a message.
func procList(ps []proc) string {
	parts := make([]string, len(ps))
	for i, p := range ps {
		parts[i] = p.String()
	}
	return strings.Join(parts, ", ")
}
