package netns

import (
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"

	"nmb/internal/testbed/host"
	"nmb/internal/testbed/tier"
)

// Unit tier: the decisions of the namespace tier on recorded inputs, without any namespace.

func bedMarker() marker {
	return marker{Test: "TestX", UID: 1000, GID: 1000, UserNS: nsID{4, 1}, NetNS: nsID{4, 2},
		Tmp: "/c", Opts: "u0", SubUID: idRange{100000, 65536}, SubGID: idRange{100000, 65536}}
}

func TestMarkerRoundTripAndRefusals(t *testing.T) {
	m := bedMarker()
	m.Stage, m.Users, m.Parent, m.Cap1 = 2, true, []string{FindSameUserNS, FindInitialMap}, "0000000000000000"
	got, err := parseMarker(m.encode())
	if err != nil || got.encode() != m.encode() || !slices.Equal(got.Parent, m.Parent) {
		t.Fatalf("round trip: %+v, %v", got, err)
	}
	enc := m.encode()
	bad := []string{
		"", enc + ";test=TestY", strings.Replace(enc, "test=TestX", "test=../x", 1),
		strings.Replace(enc, "tmp=/c", "tmp=c", 1), strings.Replace(enc, "stage=2", "stage=3", 1),
		strings.Replace(enc, "uid=1000", "uid=-1", 1), strings.Replace(enc, "userns=4:1", "userns=4", 1),
		strings.Replace(enc, ";opts=u0", "", 1),
	}
	for _, s := range bad {
		if _, err := parseMarker(s); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
	rm := roleMarker{Test: "TestX", Role: "client", Nested: true, Bed: m}
	if r, err := parseRoleMarker(rm.encode()); err != nil || r.Role != "client" || !r.Nested {
		t.Fatalf("role marker: %+v %v", r, err)
	}
	if _, err := parseRoleMarker("TestX|Bad Role|false|" + enc); err == nil {
		t.Error("a bad role name was accepted")
	}
}

// fakeProc is a recorded view of a process's namespaces and maps.
type fakeProc struct {
	user, net nsID
	owned     bool
	uid, gid  string
	fail      bool
}

func (f fakeProc) ns(kind string) (nsID, error) {
	if f.fail {
		return nsID{}, fs.ErrPermission
	}
	if kind == "user" {
		return f.user, nil
	}
	return f.net, nil
}

func (f fakeProc) netOwnedByOwnUser() (bool, error) { return f.owned, nil }

func (f fakeProc) idMap(kind string) (string, error) {
	if kind == "uid" {
		return f.uid, nil
	}
	return f.gid, nil
}

// 5.4.1 "Fail closed": the child-side check on the shapes it meets. The initial namespace (the
// parent in run N, or a bed started by mistake by real root) is refused for its map; F-00's
// offline wrapper is refused because its network namespace is not its user namespace's.
func TestChildCheckFindings(t *testing.T) {
	m := bedMarker()
	users := m
	users.Users = true
	cases := []struct {
		name string
		m    marker
		v    fakeProc
		want []string
	}{
		{"one-user bed", m, fakeProc{nsID{4, 7}, nsID{4, 8}, true, "0 1000 1\n", "         0       1000          1\n", false}, nil},
		{"users bed", users, fakeProc{nsID{4, 7}, nsID{4, 8}, true, "0 1000 1\n1 100000 65536\n", "0 1000 1\n1 100000 65536\n", false}, nil},
		{"initial namespace with the marker", m, fakeProc{nsID{4, 1}, nsID{4, 2}, true, "0 0 4294967295\n", "0 0 4294967295\n", false},
			[]string{FindSameUserNS, FindSameNetNS, FindInitialMap, FindUnexpectedMap}},
		{"real root, own namespaces", m, fakeProc{nsID{4, 7}, nsID{4, 8}, true, "0 0 4294967295\n", "0 0 4294967295\n", false},
			[]string{FindInitialMap, FindUnexpectedMap}},
		{"F-00 offline wrapper", m, fakeProc{nsID{4, 7}, nsID{4, 8}, false, "1000 0 1\n", "1000 0 1\n", false},
			[]string{FindForeignNetNS, FindUnexpectedMap}},
		{"users bed with another range", users, fakeProc{nsID{4, 7}, nsID{4, 8}, true, "0 1000 1\n1 200000 65536\n", "0 1000 1\n1 100000 65536\n", false},
			[]string{FindUnexpectedMap}},
		{"unreadable", m, fakeProc{fail: true, uid: "0 1000 1", gid: "0 1000 1"}, []string{FindUnreadable}},
	}
	for _, c := range cases {
		if got := childFindings(c.m, c.v); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	nested := roleMarker{Nested: true, Bed: m}
	for _, ok := range []fakeProc{cases[4].v, {nsID{4, 7}, nsID{4, 8}, false, "0 0 1\n", "0 0 1\n", false}} {
		if got := roleFindings(nested, ok); len(got) != 0 {
			t.Errorf("a nested role in the bed (map %q) refused: %v", ok.uid, got)
		}
	}
	if got := roleFindings(nested, cases[3].v); !slices.Contains(got, FindInitialMap) {
		t.Errorf("a nested role in the initial namespace accepted: %v", got)
	}
	// A role marker forged in a plain "unshare -r" shell on the host: its own user namespace,
	// the host's network namespace (not its own; the marker names other ones), and the map of
	// an unprivileged user, to the caller's own uid. A nested role must map to the bed's 0.
	plain := fakeProc{nsID{4, 9}, nsID{4, 10}, false, "0 1000 1\n", "0 1000 1\n", false}
	if got := roleFindings(nested, plain); !slices.Contains(got, FindUnexpectedMap) {
		t.Errorf("a forged nested role in an unshare -r shell accepted: %v", got)
	}
}

// KF-0001, brief F-06 5.4.1 and section 6: the test process's path through Run, with a faked
// real uid of 0, fails with the refusal before anything of a bed is started (the start is never
// reached); with uid 1000 the same path goes on to the start. Neither runs the bed's function.
func TestRefusesRealRoot(t *testing.T) {
	for _, c := range []struct {
		uid     int
		refused bool
	}{{0, true}, {1000, false}} {
		started := false
		rec := host.NewRecorder(t)
		rec.Run(func(tb testing.TB) {
			run(tb, func(*Bed) { t.Errorf("uid %d: the bed's function ran in the test process", c.uid) }, nil,
				entry{realUID: func() int { return c.uid }, start: func(testing.TB, config) { started = true }})
		})
		refusal := strings.Contains(strings.Join(rec.Errors(), "\n"), "KF-0001")
		if rec.Failed() != c.refused || refusal != c.refused || started == c.refused {
			t.Errorf("uid %d: failed %v, KF-0001 refusal %v, start reached %v; want refused %v", c.uid, rec.Failed(), refusal, started, c.refused)
		}
	}
}

// fakeSys is a recorded /etc/subuid, /etc/subgid, user table and helper set.
type fakeSys struct {
	files   map[string]string
	helpers []string
	name    string
}

func (f fakeSys) read(path string) ([]byte, error) {
	if v, ok := f.files[path]; ok {
		return []byte(v), nil
	}
	return nil, fs.ErrNotExist
}

func (f fakeSys) executable(path string) bool { return slices.Contains(f.helpers, path) }

func (f fakeSys) userName(uint32) (string, error) {
	if f.name == "" {
		return "", errors.New("unknown uid")
	}
	return f.name, nil
}

func goodSys() fakeSys {
	return fakeSys{
		files:   map[string]string{"/etc/subuid": "other:300000:65536\nalice:100000:65536\n", "/etc/subgid": "1000:100000:70000\n"},
		helpers: []string{"/usr/bin/newuidmap", "/usr/bin/newgidmap"},
		name:    "alice",
	}
}

// The Users plan reads the range by name or by uid, caps it at 65,536 and finds the helpers by
// absolute path.
func TestUsersPlanFromSubordinateFiles(t *testing.T) {
	p, nr := planUsers(goodSys(), 1000, 2)
	if nr.Reason != "" || p.sub != (idRange{100000, 1}) || p.subg != (idRange{100000, 1}) || p.uidmap != "/usr/bin/newuidmap" {
		t.Fatalf("plan %+v, %+v", p, nr)
	}
	// Exactly n-1 subordinate ids are mapped, and the nodes' ping_group_range is the bed's gids
	// 0 to n-1, never wider than the map (the kernel refuses unmapped gids with EINVAL).
	if p, _ := planUsers(goodSys(), 1000, 65537); p.sub.Count != 65536 || p.subg.Count != 65536 {
		t.Errorf("65537 users: %+v", p)
	}
	// subgid(5) is keyed by the user's name or uid, as subuid(5): a line under the uid counts, a
	// line under a number that is only a gid does not.
	byUID := goodSys()
	byUID.files = map[string]string{"/etc/subuid": "1000:100000:65536\n", "/etc/subgid": "1001:300000:65536\n1000:200000:65536\n"}
	if p, nr := planUsers(byUID, 1000, 2); nr.Reason != "" || p.subg != (idRange{200000, 1}) {
		t.Errorf("subgid keyed by uid: %+v %+v", p, nr)
	}
	for users, want := range map[int]string{0: "0 0", 2: "0 1", 1000: "0 999"} {
		if got := pingGroupRange(config{users: users}); got != want {
			t.Errorf("ping_group_range for %d users: %q, want %q", users, got, want)
		}
	}
}

// 5.4.1 point 4: no line for the user, or a range too small, is "not run: no subordinate ids".
func TestUsersNotRunWithoutSubordinateIds(t *testing.T) {
	none := goodSys()
	none.files = map[string]string{"/etc/subuid": "other:300000:65536\n", "/etc/subgid": "other:300000:65536\n"}
	small := goodSys()
	small.files = map[string]string{"/etc/subuid": "alice:100000:2\n", "/etc/subgid": "alice:100000:2\n"}
	missing := goodSys()
	missing.files = nil
	for name, sys := range map[string]fakeSys{"no line": none, "too small": small, "no files": missing} {
		if _, nr := planUsers(sys, 1000, 5); nr.Reason != tier.ReasonNoSubordinateIDs {
			t.Errorf("%s: %+v", name, nr)
		}
	}
}

// 5.4.1 point 4: newuidmap or newgidmap missing from the fixed folders is "not run: newuidmap
// missing"; a copy elsewhere (on PATH) does not count.
func TestUsersNotRunWithoutNewuidmap(t *testing.T) {
	sys := goodSys()
	sys.helpers = []string{"/usr/local/bin/newuidmap", "/usr/local/bin/newgidmap", "/usr/bin/newuidmap"}
	if _, nr := planUsers(sys, 1000, 2); nr.Reason != tier.ReasonNewuidmapMissing {
		t.Fatalf("got %+v", nr)
	}
}

// The helper's EPERM is "not run" with its message; another failure is not turned into one.
func TestNewuidmapRefusalClassified(t *testing.T) {
	msg := "newuidmap: write to uid_map failed: Operation not permitted\n"
	nr, ok := classifyMapError(true, msg)
	if !ok || nr.Reason != tier.ReasonNewuidmapRefused || !strings.Contains(nr.Detail, "uid_map failed") {
		t.Fatalf("got %+v %v", nr, ok)
	}
	for _, c := range []struct {
		exited bool
		msg    string
	}{{true, "newuidmap: uid range [1-2) -> [100000-100001) not allowed\n"}, {false, msg}} {
		if _, ok := classifyMapError(c.exited, c.msg); ok {
			t.Errorf("classified %+v as not run", c)
		}
	}
}

// 5.4.7: a refused clone is "not run: user namespaces refused" with its errno, for the errnos a
// kernel or a sandbox gives; another start error stays an error.
func TestCloneRefusedErrnos(t *testing.T) {
	for _, e := range []syscall.Errno{syscall.EPERM, syscall.EINVAL, syscall.ENOSPC, syscall.EUSERS, syscall.ENOSYS} {
		err := &os.PathError{Op: "fork/exec", Path: "/x", Err: e}
		if got, ok := cloneRefused(err); !ok || got != e {
			t.Errorf("%v: %v %v", e, got, ok)
		}
	}
	for _, e := range []syscall.Errno{syscall.ENOENT, syscall.EACCES} {
		if _, ok := cloneRefused(&os.PathError{Op: "fork/exec", Path: "/x", Err: e}); ok {
			t.Errorf("%v (an execve error) taken as a refusal", e)
		}
	}
}

// 5.4.7: a module counts when it is loaded or built in; names compare with dashes as
// underscores; unreadable files count as "not there".
func TestHaveModuleFromFiles(t *testing.T) {
	src := fakeModules{
		l: "bridge 311296 0 - Live 0x0000000000000000\nsch_netem 20480 0 - Live 0x0000000000000000\n",
		b: "kernel/drivers/net/veth.ko\nkernel/net/netfilter/nf_tables.ko\nkernel/drivers/net/dummy-x.ko\n",
	}
	for _, m := range []string{"bridge", "sch_netem", "veth", "nf_tables", "dummy_x"} {
		if !haveModule(src, m) {
			t.Errorf("%s not found", m)
		}
	}
	for _, m := range []string{"tun", "macvlan", "8021q"} {
		if haveModule(src, m) {
			t.Errorf("%s found", m)
		}
	}
	if haveModule(unreadableModules{}, "veth") {
		t.Error("unreadable files gave a module")
	}
}

type unreadableModules struct{}

func (unreadableModules) loaded() (string, error)  { return "", fs.ErrPermission }
func (unreadableModules) builtin() (string, error) { return "", fs.ErrPermission }

// The knob of module loading is 1 or unset; anything else is an error, never a default.
func TestAllowModuleLoadKnob(t *testing.T) {
	t.Setenv(envModuleLoad, "1")
	if ok, err := allowModuleLoad(); !ok || err != nil {
		t.Fatalf("1: %v %v", ok, err)
	}
	t.Setenv(envModuleLoad, "yes")
	if _, err := allowModuleLoad(); err == nil {
		t.Fatal("yes accepted")
	}
	// Box mode never loads a module, even when the variable of the PC's run N is set as well.
	t.Setenv(envModuleLoad, "1")
	t.Setenv(tier.EnvOnBox, "1")
	if ok, err := allowModuleLoad(); ok || err == nil {
		t.Fatalf("1 in box mode: %v %v", ok, err)
	}
}

// Options are checked: Users needs 2 or more, a role a valid name, once.
func TestOptionsValidated(t *testing.T) {
	fn := func(testing.TB) []byte { return nil }
	for _, opts := range [][]Option{{Users(1)}, {Users(maxSubordinate + 2)}, {Role("Bad", fn)}, {Role("a", fn), Role("a", fn)}, {Role("a", nil)}} {
		if _, err := newConfig(opts); err == nil {
			t.Errorf("accepted %d options", len(opts))
		}
	}
	if c, err := newConfig([]Option{Users(2), NoUnprivICMP()}); err != nil || c.key() != "u2,noicmp" {
		t.Fatalf("%+v %v", c, err)
	}
}

// The parent relays the child's output so that neither test2json nor tier.Report reads the
// child's result or marker lines as its own, and takes the child's not-run line over.
func TestRelayAndChildNotRun(t *testing.T) {
	out := []byte("=== RUN   TestX\n    x_test.go:9: NMB-TIER netns test=TestX\n    m.go:1: " + tier.MarkNotRun +
		" tier=netns feature=- test=TestX reason=module-not-loaded detail=\"module veth not loaded\"\n--- SKIP: TestX (0.00s)\n")
	r := relay(out)
	if r2 := relay([]byte("    x.go:1: " + markBedRan + " test=TestX\n")); strings.Contains(r2, markBedRan) {
		t.Fatalf("relayed text keeps the bed line: %s", r2)
	}
	if strings.Contains(r, tier.MarkNotRun) || strings.Contains(r, tier.MarkTier) || strings.Contains(r, "\n---") || strings.Contains(r, "\n===") {
		t.Fatalf("relayed text keeps markers:\n%s", r)
	}
	nr, feature, ok := childNotRun(out, "TestX")
	if !ok || nr.Reason != tier.ReasonModuleNotLoaded || nr.Detail != "module veth not loaded" || feature != "-" {
		t.Fatalf("got %+v %q %v", nr, feature, ok)
	}
	if _, _, ok := childNotRun([]byte(strings.Replace(string(out), "module-not-loaded", "made-up", 1)), "TestX"); ok {
		t.Error("an unknown reason was taken over")
	}
}

// A child that passed is passed, even when its output holds a not-run line (a recorder's log in
// a test of the not-run path), but only with its bed line (it ran the test's function) and no
// skipped subtest: a subtest that ended not run makes the test not run, a silent one fails it.
// Only a skipped child is not run. A child that ran no test fails.
func TestReportChildUsesTheChildsResult(t *testing.T) {
	notRunLine := "    m.go:1: " + tier.MarkNotRun + " tier=netns feature=- test=TestX reason=module-not-loaded detail=\"d\"\n"
	ran := "    x_test.go:9: " + markBedRan + " test=TestX\n"
	subNotRun := "        m.go:1: " + tier.MarkNotRun + " tier=netns feature=- test=TestX/case reason=module-not-loaded detail=\"d\"\n"
	cases := []struct {
		out             string
		skipped, failed bool
	}{
		{"=== RUN   TestX\n" + notRunLine + ran + "--- PASS: TestX (0.00s)\nPASS\n", false, false},
		{"=== RUN   TestX\n" + notRunLine + "--- PASS: TestX (0.00s)\nPASS\n", false, true},
		{"=== RUN   TestX\n    x_test.go:9: " + markBedRan + " test=TestY\n--- PASS: TestX (0.00s)\nPASS\n", false, true},
		{"=== RUN   TestX\n" + notRunLine + "--- SKIP: TestX (0.00s)\nPASS\n", true, false},
		{"testing: warning: no tests to run\nPASS\n", false, true},
		{"=== RUN   TestX\n--- SKIP: TestX (0.00s)\nPASS\n", false, true},
		{"=== RUN   TestX\n=== RUN   TestX/case\n" + subNotRun + "    --- SKIP: TestX/case (0.00s)\n" + ran + "--- PASS: TestX (0.00s)\nPASS\n", true, false},
		{"=== RUN   TestX\n=== RUN   TestX/case\n    --- SKIP: TestX/case (0.00s)\n" + ran + "--- PASS: TestX (0.00s)\nPASS\n", false, true},
	}
	for i, c := range cases {
		rec := host.NewRecorder(t)
		rec.Run(func(tb testing.TB) { reportChild(namedTB{tb, "TestX"}, bedResult{out: []byte(c.out)}) })
		if rec.Skipped() != c.skipped || rec.Failed() != c.failed {
			t.Errorf("case %d: skipped %v failed %v, want %v %v", i, rec.Skipped(), rec.Failed(), c.skipped, c.failed)
		}
	}
	rec := host.NewRecorder(t)
	rec.Run(func(tb testing.TB) { reportChild(namedTB{tb, "TestX"}, bedResult{out: []byte(cases[6].out)}) })
	if !strings.Contains(strings.Join(rec.Logs(), "\n"), "detail=\"subtest TestX/case: d\"") {
		t.Errorf("the subtest's not-run line does not name it: %q", rec.Logs())
	}
}

// The bed calls the test's function and prints its line only after the function returned: a
// function that fails or skips gets no line, so the parent never takes the bed's own end for the
// function's pass.
func TestRunInBedCallsTheFunction(t *testing.T) {
	called := 0
	rec := host.NewRecorder(t)
	rec.Run(func(tb testing.TB) { runInBed(tb, &Bed{}, func(*Bed) { called++ }) })
	if called != 1 || rec.Failed() || !slices.Contains(rec.Logs(), markBedRan+" test="+rec.Name()) {
		t.Fatalf("called %d times, failed %v, logs %q", called, rec.Failed(), rec.Logs())
	}
	rec = host.NewRecorder(t)
	rec.Run(func(tb testing.TB) { runInBed(tb, &Bed{}, func(*Bed) { tb.Fatal("the function failed") }) })
	if !rec.Failed() || strings.Contains(strings.Join(rec.Logs(), "\n"), markBedRan) {
		t.Fatalf("a failing function: failed %v, logs %q", rec.Failed(), rec.Logs())
	}
}

// namedTB gives a recorder another test name.
type namedTB struct {
	testing.TB
	name string
}

func (n namedTB) Name() string { return n.name }

// F-06b narrow round (2026-11-18): stage 2 of a Users bed takes its parent as alive only while
// descriptor 3 is a pipe read end with a writer and nothing to read (keepParentDeath).
func TestParentHoldsTheReleasePipe(t *testing.T) {
	var p [2]int
	if err := syscall.Pipe2(p[:], syscall.O_CLOEXEC); err != nil {
		t.Fatal(err)
	}
	r, w := int32(p[0]), p[1] // #nosec G115 -- a descriptor number from pipe2
	defer func() { _ = syscall.Close(p[0]) }()
	if err := parentHolds(r); err != nil {
		t.Errorf("a writer, nothing to read: %v, want nil", err)
	}
	if _, err := syscall.Write(w, []byte("g")); err != nil {
		t.Fatal(err)
	}
	if err := parentHolds(r); err == nil || !strings.Contains(err.Error(), FindParentGone) {
		t.Errorf("a byte to read: %v, want %s", err, FindParentGone)
	}
	var b [1]byte
	if _, err := syscall.Read(p[0], b[:]); err != nil {
		t.Fatal(err)
	}
	_ = syscall.Close(w)
	if err := parentHolds(r); err == nil || !strings.Contains(err.Error(), FindParentGone) {
		t.Errorf("the writer gone: %v, want %s", err, FindParentGone)
	}
}
