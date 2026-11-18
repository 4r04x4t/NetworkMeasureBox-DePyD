package statefile

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"

	"nmb/internal/testbed/host"
)

// accessWrite is access(2)'s W_OK.
const accessWrite = 0o2

// T-C03-44 (T-FILE-6; KF-0290, REQ-AR-0049): a missing or unwritable root is an error and
// nothing is written anywhere else (no fallback folder, no home folder, no temporary folder); the
// files of every root and the private HOME, TMPDIR and GOTMPDIR are compared before and after
// (host.Guard checks the private folders of this test; host.Main those of the binary).
func TestNoFallbackForAMissingOrUnwritableRoot(t *testing.T) {
	host.Guard(t)
	p := host.Layout(t)
	before := snapshot(t, p)
	statePath, _ := p.Dir(host.RootState)
	_, err := OpenRoot("STATE", filepath.Join(statePath, "missing"), rootRule())
	wantReason(t, err, ReasonMissing)
	f := fixtureAt(t, p, statePath, "ro")
	if err := os.Chmod(f.path, 0o550); err != nil { // #nosec G302 -- an unwritable test folder
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(f.path, 0o750) }() // #nosec G302 -- the folder's mode back, for the cleanup
	r := FileRule{UID: me(), GID: AnyGroup, Mode: 0o600, MaxBytes: 64}
	ro, err := f.root.Sub("ro", DirRule{UID: me(), GID: AnyGroup, Mode: 0o550})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ro.Close() }()
	write, appendTo := ro, ro
	if syscall.Access(f.path, accessWrite) == nil {
		// The process may write into a 0550 folder (CAP_DAC_OVERRIDE, as root of a plain
		// "unshare -rn"; review round 2): the kernel's refusal is given by the seam instead,
		// so the no-fallback check still runs (the gate's remap to the real uid has the real one).
		t.Log("the process overrides file modes: EACCES comes from the system-call seam")
		write = withOps(ro, &failOps{failOp: "create", failNth: 1, errno: syscall.EACCES})
		appendTo = withOps(ro, &failOps{failOp: "openat", failNth: 2, errno: syscall.EACCES})
	}
	if err := write.WriteAtomic("box.json", []byte("{}"), r); err == nil {
		t.Fatal("a write into an unwritable folder succeeded")
	}
	if _, err := appendTo.OpenAppend("box.jsonl", r); err == nil {
		t.Fatal("an append into an unwritable folder succeeded")
	}
	wantAfter := append(slices.Clone(before), "STATE/ro") // the folder this test made
	slices.Sort(wantAfter)
	if after := snapshot(t, p); !slices.Equal(after, wantAfter) {
		t.Fatalf("files changed: before %v, after %v", before, after)
	}
}

// A root that is writable by group or others, owned by someone else, given by a relative or
// unclean path, or a folder of another mode than the rule's, is refused.
func TestUnsafeRootsRefused(t *testing.T) {
	p := host.Layout(t)
	base := p.Base()
	open := filepath.Join(base, "open")
	mkdirMode(t, open, 0o777)
	_, err := OpenRoot("X", open, rootRule())
	wantReason(t, err, ReasonBadFolder)
	group := filepath.Join(base, "group")
	mkdirMode(t, group, 0o770)
	_, err = OpenRoot("X", group, rootRule())
	wantReason(t, err, ReasonBadFolder)
	_, err = OpenRoot("X", base, DirRule{UID: someoneElse(), GID: AnyGroup})
	wantReason(t, err, ReasonWrongOwner)
	for _, bad := range []string{"state", base + "/../" + filepath.Base(base), base + "/"} {
		_, err = OpenRoot("X", bad, rootRule())
		wantReason(t, err, ReasonBadName)
	}
	_, err = OpenRoot("X", group, DirRule{UID: me(), GID: AnyGroup, Mode: 0o777})
	wantReason(t, err, ReasonBadRule)
	exact := filepath.Join(base, "exact")
	mkdirMode(t, exact, 0o755)
	_, err = OpenRoot("X", exact, DirRule{UID: me(), GID: AnyGroup, Mode: 0o750})
	wantReason(t, err, ReasonBadFolder)
	file := filepath.Join(base, "file")
	touch(t, file)
	_, err = OpenRoot("X", file, rootRule())
	wantReason(t, err, ReasonBadFolder)
	othersWritable(t, base)
}

// othersWritable (review round 1): a folder writable by others is refused under every rule, also
// where the group may write (a rule with an exact mode never names one, DirRule.check), and a
// folder of another group than the rule's is refused.
func othersWritable(t *testing.T, base string) {
	t.Helper()
	for _, mode := range []os.FileMode{0o757, 0o703, 0o702} {
		dir := filepath.Join(base, "others-"+mode.String())
		mkdirMode(t, dir, mode)
		_, err := OpenRoot("X", dir, rootRule())
		wantReason(t, err, ReasonBadFolder)
	}
	mine := filepath.Join(base, "mine")
	mkdirMode(t, mine, 0o750)
	_, err := OpenRoot("X", mine, DirRule{UID: me(), GID: foreignGID(t)})
	wantReason(t, err, ReasonBadFolder)
	if d, err := OpenRoot("X", mine, DirRule{UID: me(), GID: int64(os.Getegid())}); err != nil {
		t.Fatalf("the folder's own group: %v", err)
	} else {
		_ = d.Close()
	}
}

// snapshot lists every file and folder below the layout's roots, by root-relative name.
func snapshot(t *testing.T, p *host.Paths) []string {
	t.Helper()
	var out []string
	for name, dir := range p.Roots() {
		_ = filepath.WalkDir(dir, func(path string, _ fs.DirEntry, err error) error {
			if err == nil && path != dir {
				rel, _ := filepath.Rel(dir, path)
				out = append(out, name+"/"+rel)
			}
			return nil
		})
	}
	slices.Sort(out)
	return out
}
