package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func site(fn string, nr uint32) finding { return finding{kindSite, fn, nr, true, viaSyscall, 0x10} }

// linkedFixture: write and exit_group are allowed (testLists); read, close and clone3 are in
// the table and refused; 4441 is not in the table.
func linkedFixture() ([]finding, map[refusedKey]string) {
	found := []finding{
		site("runtime.write1", 4004), site("syscall.write", 4004), site("runtime.exit", 4246),
		site("syscall.read", 4003),
		site("os.probe", 4435),
		site("runtime.netpoll", 4441),
		{kindSite, "runtime.perThread", 0, false, "pkg.stub", 0x20},
		{kindStub, "pkg.stub", 4, true, viaSyscall, 0x30},
	}
	reviewed := map[refusedKey]string{
		{"read", "syscall.read"}:    "r",
		{"clone3", "os.probe"}:      "r",
		{"4441", "runtime.netpoll"}: "r",
		{"?", "runtime.perThread"}:  "r",
	}
	return found, reviewed
}

// Finding 2: every linked call is listed with the filter's answer; a stub is no call.
func TestLinkedCalls(t *testing.T) {
	found, reviewed := linkedFixture()
	calls := linkedCalls(testLists(), found)
	var got []string
	for _, c := range calls {
		got = append(got, c.Call+"="+strings.Join(c.Funcs, ",")+map[bool]string{true: " allowed", false: " refused"}[c.Allowed])
	}
	want := "4441=runtime.netpoll refused; ?=runtime.perThread refused; clone3=os.probe refused; exit_group=runtime.exit allowed; " +
		"read=syscall.read refused; write=runtime.write1,syscall.write allowed"
	if strings.Join(got, "; ") != want {
		t.Fatalf("calls %q\nwant  %q", strings.Join(got, "; "), want)
	}
	if p := linkedProblems(calls, reviewed); len(p) != 0 {
		t.Fatalf("reviewed fixture has problems: %v", p)
	}
}

// Finding 2: a refused call that is not reviewed fails, per function; so does a site without
// a constant number, and a reviewed line nothing matches any more.
func TestLinkedProblems(t *testing.T) {
	cases := []struct {
		name   string
		change func(found *[]finding, reviewed map[refusedKey]string)
		want   string
	}{
		{"new refused call", func(f *[]finding, _ map[refusedKey]string) { *f = append(*f, site("os.wait", 4006)) },
			"close in os.wait is linked but the filter refuses it"},
		{"reviewed call from another function", func(f *[]finding, _ map[refusedKey]string) { *f = append(*f, site("os.other", 4003)) },
			"read in os.other is linked but the filter refuses it"},
		{"new number outside the table", func(f *[]finding, _ map[refusedKey]string) { *f = append(*f, site("os.new", 4999)) },
			"4999 in os.new is linked but the filter refuses it"},
		{"number 0 is a number", func(f *[]finding, _ map[refusedKey]string) { *f = append(*f, site("os.zero", 0)) },
			"0 in os.zero is linked but the filter refuses it"},
		{"new site without a constant", func(f *[]finding, _ map[refusedKey]string) {
			*f = append(*f, finding{kindSite, "os.dyn", 0, false, "pkg.stub", 0x40})
		}, "? in os.dyn issues a system call whose number is not a constant"},
		{"review removed", func(_ *[]finding, r map[refusedKey]string) { delete(r, refusedKey{"clone3", "os.probe"}) },
			"clone3 in os.probe is linked but the filter refuses it"},
		{"review of ? removed", func(_ *[]finding, r map[refusedKey]string) { delete(r, refusedKey{"?", "runtime.perThread"}) },
			"? in runtime.perThread issues a system call whose number is not a constant"},
		{"stale review", func(_ *[]finding, r map[refusedKey]string) { r[refusedKey{"close", "os.gone"}] = "r" },
			"names close in os.gone, which no scanned program has as a refused call any more"},
		{"review of an allowed call", func(_ *[]finding, r map[refusedKey]string) { r[refusedKey{"write", "syscall.write"}] = "r" },
			"names write in syscall.write, which no scanned program has as a refused call any more"},
	}
	for _, c := range cases {
		found, reviewed := linkedFixture()
		c.change(&found, reviewed)
		p := linkedProblems(linkedCalls(testLists(), found), reviewed)
		if len(p) != 1 || !strings.Contains(p[0], c.want) {
			t.Errorf("%s: %q, want one problem with %q", c.name, p, c.want)
		}
	}
}

func TestParseLinked(t *testing.T) {
	good := "# c\nwait4\tsyscall.wait4\treason one\n4441\truntime.x\tr\n?\truntime.(*T).m\tr\nwait4\tos.other\tr\n"
	m, err := parseLinked(strings.NewReader(good))
	if err != nil || len(m) != 4 || m[refusedKey{"wait4", "syscall.wait4"}] != "reason one" {
		t.Fatal(m, err)
	}
	for _, bad := range []string{"wait4\tsyscall.wait4\n", "wait4\tsyscall.wait4\t \n", "wait4\t\tr\n", "Wait4\tf\tr\n", "wait 4\tf\tr\n",
		"wait4\t f\tr\n", "??\tf\tr\n", "-1\tf\tr\n", "wait4\tf\tr\tmore\n", "wait4\tf\tr\nwait4\tf\tother\n"} {
		if _, err := parseLinked(strings.NewReader(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

// The command on files: passes with every refused call reviewed, fails without one line.
func TestLinkedCommand(t *testing.T) {
	dir := t.TempDir()
	review := "read\tsyscall.read\tr\n?\truntime.perThread\tr\n"
	files := map[string]string{
		allowFile:   "write\n",
		reserveFile: "exit_group\truntime\truntime/sys.s\tr\n",
		noSysFile:   "clone3\tr\n",
		sysnumFile:  "write\t4004\nread\t4003\nexit_group\t4246\nclone3\t4435\n",
		linkedFile:  review,
		"a.txt":     "site\truntime.write1\t4004\tsyscall\t0x10\nsite\tsyscall.read\t4003\tpkg.stub\t0x20\nstub\tpkg.stub\t4\tsyscall\t0x30\n",
		"b.txt":     "site\truntime.exit\t4246\tsyscall\t0x10\nsite\truntime.perThread\t?\tpkg.stub\t0x20\n",
	}
	for name, text := range files {
		if err := writeFile(filepath.Join(dir, name), []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	o := options{dir: dir, sites: multiFlag{filepath.Join(dir, "a.txt"), filepath.Join(dir, "b.txt")}}
	var out strings.Builder
	if err := cmdLinked(o, &out); err != nil {
		t.Fatal(err, out.String())
	}
	want := "?\tREFUSED\truntime.perThread\nexit_group\tallowed\truntime.exit\nread\tREFUSED\tsyscall.read\nwrite\tallowed\truntime.write1\n" +
		"4 linked calls in 2 listings: 2 allowed, 2 refused and reviewed in " + linkedFile + "\n"
	if out.String() != want {
		t.Fatalf("listing:\n%s\nwant:\n%s", out.String(), want)
	}
	for _, drop := range []string{"read\tsyscall.read\tr\n", "?\truntime.perThread\tr\n"} {
		if err := writeFile(filepath.Join(dir, linkedFile), []byte(strings.Replace(review, drop, "", 1))); err != nil {
			t.Fatal(err)
		}
		if err := cmdLinked(o, &out); err == nil || !strings.Contains(err.Error(), strings.SplitN(drop, "\t", 3)[1]) {
			t.Errorf("without %q: %v", drop, err)
		}
	}
	o.sites = o.sites[:1] // the listing with the ? site is not scanned: its review is stale
	if err := writeFile(filepath.Join(dir, linkedFile), []byte(review)); err != nil {
		t.Fatal(err)
	}
	if err := cmdLinked(o, &out); err == nil || !strings.Contains(err.Error(), "delete the line") {
		t.Errorf("stale line: %v", err)
	}
	if run([]string{"linked", "-dir", dir}, &out, &out) != exitUsage {
		t.Error("linked without -sites accepted")
	}
}

// The committed review file: it parses, and every call it names is one the committed lists
// refuse (the sites themselves are checked by router:seccomp-drift, which has the programs).
func TestCommittedLinkedFile(t *testing.T) {
	l, err := readLists(sandboxDir)
	if err != nil {
		t.Fatal(err)
	}
	f, err := openFile(filepath.Join(sandboxDir, linkedFile))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	reviewed, err := parseLinked(f)
	if err != nil || len(reviewed) == 0 {
		t.Fatal(len(reviewed), err)
	}
	allowed := map[string]bool{}
	for _, n := range l.names() {
		allowed[n] = true
	}
	for k := range reviewed {
		if _, known := l.Sysnum[k.Call]; allowed[k.Call] || (!known && validName(k.Call)) {
			t.Errorf("%s in %s: allowed, or a name the table lacks", k.Call, k.Func)
		}
	}
}
