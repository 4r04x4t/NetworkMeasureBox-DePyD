package statefile

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"nmb/internal/testbed/tier"
)

// T-FILE-1 (F-04c section 6): an atomic write replaces the file, leaves no temporary name and
// gives the file the rule's exact mode.
func TestWriteAtomicReplaces(t *testing.T) {
	f := newFixture(t)
	for _, content := range []string{`{"v":1}`, `{"v":2}`} {
		if err := f.dir.WriteAtomic("box.json", []byte(content), fileRule()); err != nil {
			t.Fatalf("WriteAtomic: %v", err)
		}
		got, err := os.ReadFile(filepath.Join(f.path, "box.json"))
		if err != nil || string(got) != content {
			t.Fatalf("content %q, %v; want %q", got, err, content)
		}
	}
	if n := names(t, f.path); !slices.Equal(n, []string{"box.json"}) {
		t.Fatalf("folder holds %v, want only box.json", n)
	}
}

// T-FILE-1: the temporary name is unique (pid and 16 random hex digits) and matches the sweep
// pattern, also for a name with upper-case letters that is longer than the stem.
func TestTempNamesUnique(t *testing.T) {
	seen := map[string]bool{}
	ops := systemOps{}
	long := strings.Repeat("A", MaxNameBytes)
	for i := 0; i < 1000; i++ {
		var rnd [tempRandBytes]byte
		if err := ops.Random(rnd[:]); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"box.json", long, "nmb.conf.7.20261112T101500Z.config_saved"} {
			tmp := tempName(name, ops.Pid(), rnd)
			if !isTempName(tmp) {
				t.Fatalf("temporary name %q does not match the sweep pattern", tmp)
			}
			if seen[tmp] {
				t.Fatalf("temporary name %q made twice", tmp)
			}
			seen[tmp] = true
		}
	}
}

// T-FILE-1 and T-C03-77 (first half): each step that fails (create, write, fchmod, fsync, close,
// rename) keeps the old file and leaves no temporary file; a failing folder fsync comes after
// the rename, so the new file is in place and the error says so.
func TestFailedStepKeepsOldFile(t *testing.T) {
	for _, step := range []string{"create", "write", "fchmod", "fsync", "close", "rename", "dirsync"} {
		t.Run(step, func(t *testing.T) {
			f := newFixture(t)
			if err := f.dir.WriteAtomic("box.json", []byte("old"), fileRule()); err != nil {
				t.Fatal(err)
			}
			ops := &failOps{failOp: step, failNth: 1, errno: syscall.EIO, dirfd: f.dir.fd}
			err := withOps(f.dir, ops).WriteAtomic("box.json", []byte("new"), fileRule())
			if err == nil {
				t.Fatalf("a failing %s gave no error", step)
			}
			want := "old"
			if step == "dirsync" {
				want = "new"
			}
			got, _ := os.ReadFile(filepath.Join(f.path, "box.json"))
			if string(got) != want {
				t.Fatalf("after a failing %s the file holds %q, want %q", step, got, want)
			}
			if n := names(t, f.path); !slices.Equal(n, []string{"box.json"}) {
				t.Fatalf("after a failing %s the folder holds %v", step, n)
			}
		})
	}
}

// T-C03-78 (O-F04-344): the exact mode is set on the open descriptor, whatever the umask: a
// 0640 file under umask 077 is 0640, a 0664 bridge-form file in a setgid 2775 folder made by
// the test is 0664 with the rule's group. The group half and the fstat check before the rename
// are proved through the system-call seam (rule-group, lying-fchown, mode-not-set), because the
// gate's user namespace maps one group only; with a second group of the test user the kernel's
// own setgid inheritance and its correction by fchown run as well (setgid-inheritance).
func TestExactModeAndGroup(t *testing.T) {
	old := syscall.Umask(0o077)
	defer syscall.Umask(old)
	f := newFixture(t)
	r := fileRule()
	r.Mode = 0o640
	if err := f.dir.WriteAtomic("own.json", []byte("{}"), r); err != nil {
		t.Fatal(err)
	}
	if st := stat(t, filepath.Join(f.path, "own.json")); st.Mode&permBits != 0o640 {
		t.Fatalf("own-folder file mode %#o under umask 077, want 0640", st.Mode&permBits)
	}
	bridge := filepath.Join(f.paths.Base(), "python-run")
	mkdirMode(t, bridge, 0o2775)
	bd, err := OpenRoot("PYTHON", bridge, DirRule{UID: me(), GID: AnyGroup, Mode: 0o2775})
	if err != nil {
		t.Fatalf("a setgid 2775 folder with an exact rule: %v", err)
	}
	defer func() { _ = bd.Close() }()
	gid := int64(os.Getegid())
	br := FileRule{UID: me(), GID: gid, Mode: 0o664, MaxBytes: 64 << 10}
	if err := bd.WriteAtomic("netd_state.json", []byte("{}"), br); err != nil {
		t.Fatal(err)
	}
	st := stat(t, filepath.Join(bridge, "netd_state.json"))
	if st.Mode&permBits != 0o664 || int64(st.Gid) != gid {
		t.Fatalf("bridge-form file %#o group %d, want 0664 group %d", st.Mode&permBits, st.Gid, gid)
	}
	t.Run("rule-group", func(t *testing.T) { ruleGroupThroughSeam(t, f) })
	t.Run("lying-fchown", func(t *testing.T) { groupCase(t, f, func(g *groupOps) { g.lie = true }) })
	t.Run("mode-not-set", func(t *testing.T) { groupCase(t, f, func(g *groupOps) { g.keepMode = true }) })
	t.Run("setgid-inheritance", func(t *testing.T) { secondGroupCase(t, bridge) })
}

// foreignGID is a group the test user is no member of.
func foreignGID(t *testing.T) int64 {
	t.Helper()
	groups, _ := os.Getgroups()
	for g := 4242; ; g++ {
		if g != os.Getegid() && !slices.Contains(groups, g) {
			return int64(g)
		}
	}
}

// ruleGroupThroughSeam: a rule's group the folder does not give is set with fchown(uid, gid) on
// the descriptor, before the rename, and the file is in place.
func ruleGroupThroughSeam(t *testing.T, f fixture) {
	gid := foreignGID(t)
	g := newGroupOps(gid)
	r := FileRule{UID: me(), GID: gid, Mode: 0o640, MaxBytes: 64}
	if err := withOps(f.dir, g).WriteAtomic("group.json", []byte("{}"), r); err != nil {
		t.Fatalf("WriteAtomic with the rule's group %d: %v", gid, err)
	}
	want := []string{fmt.Sprintf("fchown %d %d", me(), gid), "fchmod 0640", "renameat"}
	if got := g.recorded(); !slices.Equal(got, want) {
		t.Fatalf("calls %v, want %v", got, want)
	}
}

// refusedBeforeRename: when fstat after fchown and fchmod does not show the rule's owner, group
// and mode, the write is refused with bad_mode, the old file stays and no temporary name is left.
// keep is the kernel the old file is written with, g (changed by change) the one of the refused
// write.
func refusedBeforeRename(t *testing.T, f fixture, r FileRule, kernel func() *groupOps, change func(*groupOps)) {
	t.Helper()
	if err := withOps(f.dir, kernel()).WriteAtomic("checked.json", []byte("old"), r); err != nil {
		t.Fatal(err)
	}
	g := kernel()
	change(g)
	wantReason(t, withOps(f.dir, g).WriteAtomic("checked.json", []byte("new"), r), ReasonBadMode)
	if got, _ := os.ReadFile(filepath.Join(f.path, "checked.json")); string(got) != "old" { // #nosec G304 -- the test's own folder
		t.Fatalf("a refused write changed the file: %q", got)
	}
	if slices.Contains(g.recorded(), "renameat") {
		t.Fatal("a refused write was renamed into place")
	}
	noTempLeft(t, f.path)
}

// groupCase is refusedBeforeRename for a rule's group the test user is no member of.
func groupCase(t *testing.T, f fixture, change func(*groupOps)) {
	gid := foreignGID(t)
	r := FileRule{UID: me(), GID: gid, Mode: 0o640, MaxBytes: 64}
	refusedBeforeRename(t, f, r, func() *groupOps { return newGroupOps(gid) }, change)
}

func noTempLeft(t *testing.T, path string) {
	t.Helper()
	for _, n := range names(t, path) {
		if strings.HasSuffix(n, tempSuffix) {
			t.Fatalf("a temporary name was left: %s", n)
		}
	}
}

// T-C03-78 with F-04c 3.9.4 and O-F04-652 (review round 2, contract 1): a write sets the rule's
// owner on the descriptor (fchown(uid, gid), before fchmod and the rename) and checks it, so a
// written file always passes the strict read of the same rule. (a) The real kernel: an
// unprivileged writer that may not give the file another owner is refused, the old file is kept
// and no temporary name is left (round 1 reported success and left the writer's uid). (b) A
// kernel that may (root's CAP_CHOWN, through the seam: root's bridge-file-write for Python's
// user): the calls in their order, the file in place, and Read with the same rule takes it.
// (c) An fchown that answers success and changes nothing is refused before the rename. Root on a
// real kernel is the namespace tier's (TestOwnerOfAnotherRealUser).
func TestWriteGivesTheRuleOwner(t *testing.T) {
	f := newFixture(t)
	other := FileRule{UID: someoneElse(), GID: AnyGroup, Mode: 0o644, MaxBytes: 64}
	if err := f.dir.WriteAtomic("bridge.json", []byte("old"), fileRule()); err != nil {
		t.Fatal(err)
	}
	wantReason(t, f.dir.WriteAtomic("bridge.json", []byte("new"), other), ReasonBadMode)
	if got, _ := os.ReadFile(filepath.Join(f.path, "bridge.json")); string(got) != "old" { // #nosec G304 -- the test's own folder
		t.Fatalf("(a) a write for another owner changed the file: %q", got)
	}
	noTempLeft(t, f.path)
	root := newOwnerOps(int64(other.UID), -1)
	if err := withOps(f.dir, root).WriteAtomic("python.json", []byte(`{"a": 1}`), other); err != nil {
		t.Fatalf("(b) a writer that may give the owner: %v", err)
	}
	want := []string{fmt.Sprintf("fchown %d -1", other.UID), "fchmod 0644", "renameat"}
	if got := root.recorded(); !slices.Equal(got, want) {
		t.Fatalf("(b) calls %v, want %v", got, want)
	}
	if got, err := withOps(f.dir, root).Read("python.json", other); err != nil || string(got) != `{"a": 1}` {
		t.Fatalf("(b) the strict read of the same rule: %q, %v", got, err)
	}
	refusedBeforeRename(t, f, other, func() *groupOps { return newOwnerOps(int64(other.UID), -1) },
		func(g *groupOps) { g.lie = true })
}

// secondGroupCase: with a second group of the test user, the setgid folder gives new files that
// group, and the rule's group replaces it (the setgid effect shown, then corrected by fchown).
// The gate's user namespace maps no second group: then the case is reported as not run.
func secondGroupCase(t *testing.T, bridge string) {
	other, ok := secondGroup(t, bridge)
	if !ok {
		tier.NotRun(t, tier.TierUnit, "", tier.ReasonNoSubordinateIDs,
			"no second group of the test user is mapped (the seam cases above prove the fchown)")
	}
	d, err := OpenRoot("PYTHON", bridge, DirRule{UID: me(), GID: other, Mode: 0o2775})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	keep := FileRule{UID: me(), GID: AnyGroup, Mode: 0o664, MaxBytes: 64 << 10}
	if err := d.WriteAtomic("inherit.json", []byte("{}"), keep); err != nil {
		t.Fatal(err)
	}
	if st := stat(t, filepath.Join(bridge, "inherit.json")); int64(st.Gid) != other {
		t.Fatalf("setgid folder gave group %d, want %d", st.Gid, other)
	}
	set := keep
	set.GID = int64(os.Getegid())
	if err := d.WriteAtomic("set.json", []byte("{}"), set); err != nil {
		t.Fatal(err)
	}
	if st := stat(t, filepath.Join(bridge, "set.json")); int64(st.Gid) != set.GID {
		t.Fatalf("rule group %d not set: %d", set.GID, st.Gid)
	}
}

// secondGroup gives the folder another group of the test user, if one can be set.
func secondGroup(t *testing.T, path string) (int64, bool) {
	t.Helper()
	groups, err := os.Getgroups()
	if err != nil {
		return 0, false
	}
	for _, g := range groups {
		if g == os.Getegid() || g == 65534 {
			continue
		}
		if os.Chown(path, -1, g) == nil {
			mkdirMode(t, path, 0o2775) // chown cleared the setgid bit
			return int64(g), true
		}
	}
	return 0, false
}

func mkdirMode(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	m := mode.Perm()
	if mode&0o2000 != 0 {
		m |= os.ModeSetgid
	}
	if err := os.Chmod(path, m); err != nil {
		t.Fatal(err)
	}
}

func stat(t *testing.T, path string) syscall.Stat_t {
	t.Helper()
	var st syscall.Stat_t
	if err := syscall.Lstat(path, &st); err != nil {
		t.Fatal(err)
	}
	return st
}

// A write over the rule's limit, a rule without a mode or with a mode writable by others, and
// a rule without max_bytes are refused before anything is created.
func TestWriteRefusesBadRules(t *testing.T) {
	f := newFixture(t)
	r := fileRule()
	r.MaxBytes = 4
	wantReason(t, f.dir.WriteAtomic("a.json", []byte("12345"), r), ReasonOversized)
	for _, bad := range []FileRule{{UID: me(), MaxBytes: 10}, {UID: me(), Mode: 0o666, MaxBytes: 10},
		{UID: me(), Mode: 0o4600, MaxBytes: 10}, {UID: me(), Mode: 0o600}} {
		wantReason(t, f.dir.WriteAtomic("a.json", []byte("1"), bad), ReasonBadRule)
	}
	if n := names(t, f.path); len(n) != 0 {
		t.Fatalf("refused writes left %v", n)
	}
}
