package statefile

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// F-04c 3.9.1 "Append": whole lines with one write call each, the exact mode on a new file,
// nothing past max_bytes, a link refused.
func TestAppendWholeLinesOneWriteEach(t *testing.T) {
	old := syscall.Umask(0o077)
	defer syscall.Umask(old)
	f := newFixture(t)
	ops := &failOps{dirfd: f.dir.fd}
	r := FileRule{UID: me(), GID: AnyGroup, Mode: 0o640, MaxBytes: 32}
	a, err := withOps(f.dir, ops).OpenAppend("speed.jsonl", r)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close() }()
	if err := a.WriteLines([]byte("{\"a\":1}\n{\"b\":2}\n")); err != nil {
		t.Fatal(err)
	}
	if ops.count("write") != 1 {
		t.Fatalf("%d write calls for one flush, want 1", ops.count("write"))
	}
	wantReason(t, a.WriteLines([]byte("no newline")), ReasonBadRule)
	wantReason(t, a.WriteLines([]byte(strings.Repeat("x", 20)+"\n")), ReasonOversized)
	if err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(f.path, "speed.jsonl"))
	if string(got) != "{\"a\":1}\n{\"b\":2}\n" || a.Size() != int64(len(got)) {
		t.Fatalf("file %q, size %d", got, a.Size())
	}
	if st := stat(t, filepath.Join(f.path, "speed.jsonl")); st.Mode&permBits != 0o640 {
		t.Fatalf("mode %#o under umask 077, want 0640", st.Mode&permBits)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	wantReason(t, a.WriteLines([]byte("x\n")), ReasonClosed)
	b, err := f.dir.OpenAppend("speed.jsonl", r)
	if err != nil {
		t.Fatalf("reopening: %v", err)
	}
	defer func() { _ = b.Close() }()
	if b.Size() != int64(len(got)) {
		t.Fatalf("reopened size %d, want %d", b.Size(), len(got))
	}
}

// KF-0254's mechanism (the log writer of C-03b proves the fault): the exclusive lock on the
// folder descriptor refuses a second writer of the same folder until the first closes it.
func TestTryLockOneWriterPerFolder(t *testing.T) {
	f := newFixture(t)
	if err := f.dir.TryLock(); err != nil {
		t.Fatal(err)
	}
	second, err := f.root.Sub("speed", compRule())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = second.Close() }()
	wantReason(t, second.TryLock(), ReasonBusy)
	if err := f.dir.Close(); err != nil {
		t.Fatal(err)
	}
	if err := second.TryLock(); err != nil {
		t.Fatalf("after the first writer closed: %v", err)
	}
	_, err = f.dir.Read("x.json", fileRule())
	wantReason(t, err, ReasonClosed)
}

// T-C03-84 (O-F04-348), the library's half (the generator's refusal is F-07's specgen, with
// T-FILE-9 and T-SPEC-2): rows whose folders are not component codes carry owner_kind and group
// and pass; a row without owner_kind, a component row without owner_component, a row without a
// group, with a mode writable by others or without max_bytes is refused. The group names are
// examples (P-10 names the real groups).
func TestRegisterRowsCarryOwnerKind(t *testing.T) {
	good := []Row{
		{ID: "db.ctl", Root: "RUN", Folder: []string{"db-ctl"}, Name: "ctl.sock", OwnerKind: OwnerComponent,
			OwnerComponent: "db", Group: "nmb-dbclient", Mode: 0o660, MaxBytes: 1},
		{ID: "db.bridge", Root: "RUN", Folder: []string{"db-bridge"}, Name: "ctl.sock", OwnerKind: OwnerInit,
			Group: "nmb-bridgeclient", Mode: 0o660, MaxBytes: 1},
		{ID: "web.tls.key", Root: "STATE", Folder: []string{"web", "tls"}, Name: "server.key", OwnerKind: OwnerComponent,
			OwnerComponent: "web", Group: "nmb-tls", Mode: 0o640, MaxBytes: 16 << 10},
		{ID: "audit", Root: "PERSIST", Folder: []string{"audit"}, Name: "*.jsonl", OwnerKind: OwnerRoot,
			OwnerComponent: "maint", Group: "root", Mode: 0o600, MaxBytes: 4 << 20},
		{ID: "secrets.keep", Root: "STATE", Folder: []string{"secrets"}, Name: "secrets.keep", OwnerKind: OwnerRoot,
			OwnerComponent: "secrets", Group: "root", Mode: 0o600, MaxBytes: 64 << 10},
		{ID: "update.status", Root: "STATE", Folder: []string{"update"}, Name: "update_status.json", OwnerKind: OwnerRoot,
			OwnerComponent: "update", Group: "root", Mode: 0o600, MaxBytes: 64 << 10},
		{ID: "crash", Root: "PERSIST", Folder: []string{"crash", "<comp>"}, Name: "<comp>-<ts>-<seq>.json",
			OwnerKind: OwnerComponent, OwnerComponent: "netd", Group: "nmb-crashread", Mode: 0o640, MaxBytes: 64 << 10},
	}
	for _, r := range good {
		if err := r.Check(); err != nil {
			t.Errorf("%v", err)
		}
	}
	base := good[0]
	bad := map[string]func(*Row){
		"no owner_kind":            func(r *Row) { r.OwnerKind = "" },
		"unknown owner_kind":       func(r *Row) { r.OwnerKind = "service" },
		"component without owner":  func(r *Row) { r.OwnerComponent = "" },
		"owner not a code":         func(r *Row) { r.OwnerComponent = "db-ctl" },
		"no group":                 func(r *Row) { r.Group = "" },
		"mode writable by others":  func(r *Row) { r.Mode = 0o666 },
		"setuid mode":              func(r *Row) { r.Mode = 0o4600 },
		"no max_bytes":             func(r *Row) { r.MaxBytes = 0 },
		"unknown root":             func(r *Row) { r.Root = "HOME" },
		"folder part with a slash": func(r *Row) { r.Folder = []string{"a/b"} },
		"name with a slash":        func(r *Row) { r.Name = "../ctl.sock" },
		"no id":                    func(r *Row) { r.ID = "" },
	}
	for what, change := range bad {
		r := base
		change(&r)
		if err := r.Check(); err == nil {
			t.Errorf("a row with %s was accepted", what)
		}
	}
	if fr := good[2].FileRule(me(), 1234); fr.Mode != 0o640 || fr.MaxBytes != 16<<10 || fr.GID != 1234 {
		t.Fatalf("FileRule %+v", fr)
	}
}

// T-C03-76 for append (review round 1): the fstat check of the opened file refuses what
// O_NOFOLLOW and O_NONBLOCK let through: a hard link (its other name keeps its content), a file
// of another owner, a file over max_bytes and a FIFO that has a reader; none of them is written.
func TestAppendRefusesWhatTheOpenLetsThrough(t *testing.T) {
	f := newFixture(t)
	outside := filepath.Join(f.paths.Base(), "outside.jsonl")
	if err := os.WriteFile(outside, []byte("{\"keep\":1}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(outside, filepath.Join(f.path, "hard.jsonl")); err != nil {
		t.Fatal(err)
	}
	_, err := f.dir.OpenAppend("hard.jsonl", fileRule())
	wantReason(t, err, ReasonNotRegular)
	if got, _ := os.ReadFile(outside); string(got) != "{\"keep\":1}\n" { // #nosec G304 -- the test's own file
		t.Fatalf("the hard link's other name changed: %q", got)
	}
	if err := f.dir.WriteAtomic("mine.jsonl", []byte("{}\n"), fileRule()); err != nil {
		t.Fatal(err)
	}
	other := fileRule()
	other.UID = someoneElse()
	_, err = f.dir.OpenAppend("mine.jsonl", other)
	wantReason(t, err, ReasonWrongOwner)
	small := fileRule()
	small.MaxBytes = 2
	_, err = f.dir.OpenAppend("mine.jsonl", small)
	wantReason(t, err, ReasonOversized)
	fifoWithReader(t, f)
}

// fifoWithReader: with a reader on the FIFO the non-blocking open for writing succeeds, and only
// the fstat check refuses it.
func fifoWithReader(t *testing.T, f fixture) {
	t.Helper()
	path := filepath.Join(f.path, "fifo.jsonl")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	rd, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0) // #nosec G304 -- the test's own FIFO
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rd.Close() }()
	_, err = f.dir.OpenAppend("fifo.jsonl", fileRule())
	wantReason(t, err, ReasonNotRegular)
}

// A new file that OpenAppend created and then refused (its group could not be set) is removed
// again; the rule's group is set by fchown on the descriptor (through the seam, as for
// T-C03-78), and a group fstat does not show afterwards is refused.
func TestAppendModeAndGroup(t *testing.T) {
	f := newFixture(t)
	gid := foreignGID(t)
	r := FileRule{UID: me(), GID: gid, Mode: 0o640, MaxBytes: 64}
	fail := &failOps{failOp: "fchown", failNth: 1, errno: syscall.EPERM}
	_, err := withOps(f.dir, fail).OpenAppend("new.jsonl", r)
	wantReason(t, err, ReasonBadMode)
	if n := names(t, f.path); len(n) != 0 {
		t.Fatalf("a refused new file was left: %v", n)
	}
	g := newGroupOps(gid)
	a, err := withOps(f.dir, g).OpenAppend("group.jsonl", r)
	if err != nil {
		t.Fatalf("OpenAppend with the rule's group: %v", err)
	}
	_ = a.Close()
	if got := g.recorded(); !slices.Equal(got, []string{fmt.Sprintf("fchown %d %d", me(), gid), "fchmod 0640"}) {
		t.Fatalf("calls %v", got)
	}
	lying := newGroupOps(gid)
	lying.lie = true
	_, err = withOps(f.dir, lying).OpenAppend("group.jsonl", r)
	wantReason(t, err, ReasonBadMode)
	if _, err := os.Stat(filepath.Join(f.path, "group.jsonl")); err != nil {
		t.Fatalf("a refused existing file was removed: %v", err)
	}
}

// T-C03-78 with F-04c 3.9.4 for append (review round 2, contract 1): a file OpenAppend creates is
// given the rule's owner as a written file is: refused (and removed again) where the writer may
// not give it, set through a kernel that may (the seam), and an existing file of another owner
// is never taken over (TestAppendRefusesWhatTheOpenLetsThrough).
func TestAppendGivesTheRuleOwner(t *testing.T) {
	f := newFixture(t)
	other := FileRule{UID: someoneElse(), GID: AnyGroup, Mode: 0o640, MaxBytes: 64}
	_, err := f.dir.OpenAppend("audit.jsonl", other)
	wantReason(t, err, ReasonBadMode)
	if n := names(t, f.path); len(n) != 0 {
		t.Fatalf("a refused new file was left: %v", n)
	}
	root := newOwnerOps(int64(other.UID), -1)
	a, err := withOps(f.dir, root).OpenAppend("audit.jsonl", other)
	if err != nil {
		t.Fatalf("a writer that may give the owner: %v", err)
	}
	_ = a.Close()
	if got := root.recorded(); !slices.Equal(got, []string{fmt.Sprintf("fchown %d -1", other.UID), "fchmod 0640"}) {
		t.Fatalf("calls %v", got)
	}
}

// A write that a full disk cuts short is an error and is taken back: the next line starts on its
// own, not glued to a torn one (KF-0140: the log and the persistent tail on a full disk). When the
// cut cannot be taken back, the writer refuses every later write.
func TestAppendTornWriteTakenBack(t *testing.T) {
	f := newFixture(t)
	ops := &shortWrite{failOps: &failOps{}}
	a, err := withOps(f.dir, ops).OpenAppend("tail.jsonl", fileRule())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close() }()
	if err := a.WriteLines([]byte("{\"a\":\"first\"}\n")); err != nil {
		t.Fatal(err)
	}
	ops.cut = true
	wantReason(t, a.WriteLines([]byte("{\"b\":\"torn line\"}\n")), ReasonIO)
	if err := a.WriteLines([]byte("{\"c\":\"next\"}\n")); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(f.path, "tail.jsonl")) // #nosec G304 -- the test's own folder
	if want := "{\"a\":\"first\"}\n{\"c\":\"next\"}\n"; string(got) != want || a.Size() != int64(len(want)) {
		t.Fatalf("file %q (size %d), want %q", got, a.Size(), want)
	}
	ops.cut = true
	ops.failOp, ops.failNth, ops.errno = "ftruncate", ops.count("ftruncate")+1, syscall.EIO
	wantReason(t, a.WriteLines([]byte("{\"d\":\"torn again\"}\n")), ReasonIO)
	wantReason(t, a.WriteLines([]byte("{\"e\":\"after\"}\n")), ReasonIO)
	got, _ = os.ReadFile(filepath.Join(f.path, "tail.jsonl")) // #nosec G304 -- the test's own folder
	if strings.Contains(string(got), "after") {
		t.Fatalf("a broken writer wrote on: %q", got)
	}
}
