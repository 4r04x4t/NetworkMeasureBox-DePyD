package netns_test

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"nmb/internal/testbed/host"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/tier"
)

// 5.4.7, each namespace is removed when its test ends, also when the test does not end well: a
// bed nested in a role leaves a shell running in the background that holds the bed's own
// standard output (as a program the code under test started would) and then its process ends
// without its clean-up (as a crash, a test timeout or the Pdeathsig SIGKILL of a killed test
// process end it). Its PID
// namespace ends with it, so the role's wait for that bed returns, and no process of it is left
// anywhere this bed can see, neither as this bed's child nor elsewhere. The bed itself is the
// init of a PID namespace of its own.
func TestNothingOutlivesADeadBed(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		if netns.ParentWasRoot(b) {
			holdAndDie(t, b)
			return
		}
		if os.Getpid() != 1 {
			t.Errorf("the bed is pid %d, want 1: the init of its own PID namespace", os.Getpid())
		}
		res := b.NestedRoot("crash")
		if out := string(res.Data); !res.Passed() || !strings.HasPrefix(out, "skipped=false failed=true") || !strings.Contains(out, "(exit 3)") {
			t.Errorf("a nested bed that died: %s\n%s", out, res.Output)
		}
		if left := orphans(t); len(left) > 0 {
			t.Errorf("processes of the dead bed are still there: %v", left)
		}
		if ended, err := b.EndLeftovers(); err != nil || len(ended) != 0 {
			t.Errorf("the bed had to end %v (%v), want nothing", ended, err)
		}
	}, netns.Role("crash", func(t testing.TB) []byte {
		rec := host.NewRecorder(t)
		rec.Run(func(tb testing.TB) { netns.StartPath(tb, 0) })
		return roleOutcome(rec)
	}))
}

// orphanTag names the background shell of holdAndDie in its command line.
const orphanTag = "nmb-orphan-of-a-dead-bed"

// holdAndDie starts a shell in the background that waits for a long sleep and keeps the bed's
// standard output open (through /proc/<the bed's pid>/fd/1), checks that the bed adopted it, and
// ends the bed's process at once. The shell runs, it is not stopped: a stopped process whose
// process group is orphaned gets SIGHUP from the kernel and would end by itself.
func holdAndDie(t *testing.T, b *netns.Bed) {
	t.Helper()
	res := b.Main().Exec("/bin/sh", "-c", `/bin/sh -c '/bin/sleep 3600; : `+orphanTag+`' </dev/null >/proc/$PPID/fd/1 2>&1 & echo $!`)
	pid, err := strconv.Atoi(strings.TrimSpace(string(res.Output)))
	if !res.Passed() || err != nil {
		t.Fatalf("starting the shell: exit %d %v, output %q", res.ExitCode, res.Err, res.Output)
	}
	if ppid := statPPID(t, pid); ppid != os.Getpid() {
		t.Fatalf("the shell %d has the parent %d, want the bed's process %d", pid, ppid, os.Getpid())
	}
	os.Exit(3)
}

// orphans lists the processes this bed can see whose command line holds orphanTag.
func orphans(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir("/proc")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		cmd, err := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline"))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("/proc/%s/cmdline: %v", e.Name(), err)
		}
		if bytes.Contains(cmd, []byte(orphanTag)) {
			out = append(out, e.Name()+" "+string(bytes.ReplaceAll(cmd, []byte{0}, []byte{' '})))
		}
	}
	return out
}
