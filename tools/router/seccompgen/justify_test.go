package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeSrc writes a small stand-in for GOROOT/src and a scan listing; it returns the evidence.
func fakeSrc(t *testing.T) evidence {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"runtime/sys.s":    "#define SYS_mmap\t\t4090\n#define SYS_exit_group\t4246\n",
		"syscall/zsys.go":  "func Fstat() { Syscall(SYS_FSTAT64, 0) }\nfunc x() { Syscall(SYS_FSTATFS64, 0) }\n// SYS_READAHEAD\n",
		"syscall/other.go": "package syscall\n",
		"sites/nmbd.txt": "site\tsyscall.Fstat\t4215\tsyscall.Syscall\t0x4a1c20\n" +
			"site\tsyscall.Other\t4003\tsyscall.Syscall\t0x4a1c80\n" +
			"stub\tsyscall.Syscall\t4\tsyscall\t0x4a1d00\n" +
			"site\tsyscall.Lost\t?\tsyscall.Syscall\t0x4a1e00\n",
		"sites/empty.txt": "# nothing\n",
	}
	for name, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := writeFile(p, []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	ev := evidence{traced: map[string]bool{"write": true, "getpid": true}, srcDir: dir, sites: map[string]map[uint32]string{}}
	found, from, err := readFindings([]string{filepath.Join(dir, "sites", "nmbd.txt")})
	if err != nil {
		t.Fatal(err)
	}
	ev.addSites(found, from)
	if _, _, err := readFindings([]string{filepath.Join(dir, "sites", "empty.txt")}); err == nil {
		t.Fatal("a scan listing without a site accepted")
	}
	return ev
}

func justifyLists() lists {
	return lists{
		Allow: []string{"getpid", "write"},
		Reserve: []reserveEntry{
			{"exit_group", groupRuntime, "runtime/sys.s", "r"},
			{"mmap", groupRuntime, "runtime/sys.s", "r"},
			{"fstat64", groupSyscall, "syscall/zsys.go#syscall.Fstat", "r"},
			{"restart_syscall", groupKernel, "kernel", "r"},
		},
		Sysnum: map[string]uint32{"getpid": 4020, "write": 4004, "exit_group": 4246, "mmap": 4090, "fstat64": 4215,
			"restart_syscall": 4253, "fstatfs64": 4256, "read": 4003, "readahead": 4223, "kill": 4037, "fstatfs": 4100},
	}
}

func unjustified(rows []justified) string {
	var bad []string
	for _, r := range rows {
		if r.Kind == "" {
			bad = append(bad, r.Name)
		}
	}
	return strings.Join(bad, " ")
}

// M1: every allowed call is listed with its source; a list where each has one passes.
func TestJustifyAll(t *testing.T) {
	rows := justifyAll(justifyLists(), fakeSrc(t))
	got := map[string]string{}
	for _, r := range rows {
		got[r.Name] = r.Kind
	}
	want := map[string]string{"getpid": "trace", "write": "trace", "exit_group": groupRuntime, "mmap": groupRuntime,
		"fstat64": groupSyscall, "restart_syscall": groupKernel}
	if len(rows) != len(want) {
		t.Fatalf("%d rows: %v", len(rows), rows)
	}
	for n, k := range want {
		if got[n] != k {
			t.Errorf("%s: source %q, want %q", n, got[n], k)
		}
	}
}

// M1, and finding 1 of the second round: an entry that nothing calls is found, whatever its
// reason column says; a function that is linked but issues another call is no source.
func TestJustifyNone(t *testing.T) {
	cases := map[string]reserveEntry{
		"function not linked":            {"fstatfs64", groupSyscall, "syscall/zsys.go#syscall.Fstatfs", "file system checks (later packages)"},
		"linked, issues another call":    {"fstatfs64", groupSyscall, "syscall/zsys.go#syscall.Fstat", "planted"},
		"issues it, file lacks the name": {"read", groupSyscall, "syscall/other.go#syscall.Other", "r"},
		"a stub is no source":            {"fstatfs64", groupSyscall, "syscall/zsys.go#syscall.Syscall", "r"},
		"number not a constant":          {"fstatfs64", groupSyscall, "syscall/zsys.go#syscall.Lost", "r"},
		"file without the SYS_ name":     {"fstatfs64", groupSyscall, "syscall/other.go#syscall.Fstat", "r"},
		"name only in a longer one":      {"fstatfs", groupSyscall, "syscall/zsys.go#syscall.Fstat", "r"},
		"SYS_ name of another call":      {"read", groupSyscall, "syscall/zsys.go#syscall.Fstat", "r"},
		"source without a symbol":        {"fstatfs64", groupSyscall, "syscall/zsys.go", "r"},
		"source file missing":            {"fstatfs64", groupSyscall, "syscall/gone.go#syscall.Fstat", "r"},
		"source outside the folder":      {"fstatfs64", groupSyscall, "../syms/nmbd.syms#syscall.Fstat", "r"},
		"runtime file lacks the name":    {"kill", groupRuntime, "runtime/sys.s", "r"},
		"runtime file missing":           {"kill", groupRuntime, "runtime/gone.s", "r"},
		"kernel group, user-mode call":   {"kill", groupKernel, "kernel", "r"},
		"comment mentions, not linked":   {"readahead", groupSyscall, "syscall/zsys.go#syscall.Readahead", "r"},
	}
	ev := fakeSrc(t)
	for name, e := range cases {
		l := justifyLists()
		l.Reserve = append(l.Reserve, e)
		if got := unjustified(justifyAll(l, ev)); got != e.Name {
			t.Errorf("%s: unjustified %q, want %q", name, got, e.Name)
		}
	}
	// an allow name the traces do not show has no source either
	l := justifyLists()
	l.Allow = []string{"getpid", "kill", "write"}
	if got := unjustified(justifyAll(l, ev)); got != "kill" {
		t.Errorf("untraced allow name: %q", got)
	}
	// and a trace is a source for a reserve line whose own source does not hold
	l = justifyLists()
	l.Reserve = append(l.Reserve, cases["function not linked"])
	ev.traced["fstatfs64"] = true
	if got := unjustified(justifyAll(l, ev)); got != "" {
		t.Errorf("traced reserve name: %q", got)
	}
}

// The command prints every allowed call with its source and fails with the names that have
// none. (The committed lists are checked by router:seccomp-drift, which has the traces, the
// toolchain's sources and the symbol lists.)
func TestJustifyCommand(t *testing.T) {
	ev := fakeSrc(t)
	dir := t.TempDir()
	files := map[string]string{
		allowFile:   "write\n",
		reserveFile: "mmap\truntime\truntime/sys.s\tr\nfstat64\tsyscall\tsyscall/zsys.go#syscall.Fstat\tr\n",
		noSysFile:   "clone3\tr\n",
		sysnumFile:  "write\t4004\nmmap\t4090\nfstat64\t4215\nfstatfs64\t4256\nclone3\t4435\n",
		"trace.log": "1 seccomp(1,1,2) = 0\n1 write(1,2,3) = 3\n",
	}
	for name, text := range files {
		if err := writeFile(filepath.Join(dir, name), []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	o := options{dir: dir, src: ev.srcDir, traces: multiFlag{filepath.Join(dir, "trace.log")},
		sites: multiFlag{filepath.Join(ev.srcDir, "sites", "nmbd.txt")}}
	var out strings.Builder
	if err := cmdJustify(o, &out); err != nil {
		t.Fatal(err, out.String())
	}
	want := "write\t4004\ttrace\tseen after the first seccomp call\n" +
		"mmap\t4090\truntime\truntime/sys.s\n" +
		"fstat64\t4215\tsyscall\tsyscall/zsys.go#syscall.Fstat issues it in nmbd.txt\n" +
		"3 allowed calls, each with a source\n"
	if out.String() != want {
		t.Fatalf("listing:\n%s\nwant:\n%s", out.String(), want)
	}
	// the same lists without the scan listing, and with one more line that nothing calls
	out.Reset()
	o.sites = nil
	more := files[reserveFile] + "fstatfs64\tsyscall\tsyscall/zsys.go#syscall.Fstatfs\tlater packages\n"
	if err := writeFile(filepath.Join(dir, reserveFile), []byte(more)); err != nil {
		t.Fatal(err)
	}
	err := cmdJustify(o, &out)
	if err == nil || !strings.Contains(err.Error(), "2 allowed calls without a source") ||
		!strings.Contains(err.Error(), "fstat64: ") || !strings.Contains(err.Error(), "fstatfs64: ") {
		t.Fatalf("err %v", err)
	}
	if !strings.Contains(out.String(), "fstatfs64\t4256\tNONE\t") {
		t.Fatalf("listing does not mark the line:\n%s", out.String())
	}
	if run([]string{"justify", "-dir", dir}, &out, &out) != exitUsage {
		t.Fatal("justify without -src accepted")
	}
}

// Finding 1 of the second round, as the checker planted it: a reserve line that names a
// function which is linked and issues a system call, but another one, fails the command.
func TestJustifyPlantedSymbol(t *testing.T) {
	ev := fakeSrc(t)
	dir := t.TempDir()
	files := map[string]string{
		allowFile:   "write\n",
		reserveFile: "fstat64\tsyscall\tsyscall/zsys.go#syscall.Fstat\tr\nfstatfs64\tsyscall\tsyscall/zsys.go#syscall.Fstat\tplanted\n",
		noSysFile:   "clone3\tr\n",
		sysnumFile:  "write\t4004\nfstat64\t4215\nfstatfs64\t4256\nclone3\t4435\n",
		"trace.log": "1 seccomp(1,1,2) = 0\n1 write(1,2,3) = 3\n",
	}
	for name, text := range files {
		if err := writeFile(filepath.Join(dir, name), []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	o := options{dir: dir, src: ev.srcDir, traces: multiFlag{filepath.Join(dir, "trace.log")},
		sites: multiFlag{filepath.Join(ev.srcDir, "sites", "nmbd.txt")}}
	var out strings.Builder
	err := cmdJustify(o, &out)
	if err == nil || !strings.Contains(err.Error(), "1 allowed calls without a source") ||
		!strings.Contains(err.Error(), "fstatfs64: syscall.Fstat is linked but issues 4215, not fstatfs64 (4256)") {
		t.Fatalf("planted line: err %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "fstat64\t4215\tsyscall\t") || !strings.Contains(out.String(), "fstatfs64\t4256\tNONE\t") {
		t.Fatalf("listing:\n%s", out.String())
	}
}
