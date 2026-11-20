package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

const sandboxDir = "../../../internal/sandbox"

// Lines recorded from qemu-mips-static 8.2.2 -strace (two runs into each other included).
const recorded = `1894175 rt_sigaction(SIGSEGV,NULL,0x7fffeb40) = 0
1894175 mmap(NULL,262144,PROT_READ|PROT_WRITE,MAP_PRIVATE|MAP_ANONYMOUS,-1,0) = 0x7f7e0000
1894175 seccomp(1,1,4466460,0,0,0) = -1 errno=89 (Function not implemented)
1894175 write(1,0x41a180,47)seccomp 4294967295 function not implemented 89
 = 47
1894175 futex_time64(4483296,128,0,0,0,0)1894175 getpid() = 1894175
--- SIGURG {si_signo=SIGURG, si_code=SI_TKILL, si_pid=1894175, si_uid=1000} ---
1894175 Unknown syscall 4026
1894175 exit_group(0)
`

func sysnum(t *testing.T) map[string]uint32 {
	t.Helper()
	f, err := openFile(filepath.Join(sandboxDir, sysnumFile))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	m, err := parseSysnum(f)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// A3-R12: only calls after the first seccomp count; interleaved and unknown calls are found.
func TestTraceNames(t *testing.T) {
	names, saw, err := traceNames(strings.NewReader(recorded), sysnum(t))
	if err != nil || !saw {
		t.Fatal(saw, err)
	}
	got := strings.Join(sortedKeys(names), " ")
	if want := "exit_group futex_time64 getpid ptrace write"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if _, saw, _ := traceNames(strings.NewReader("1 read(0)\n"), nil); saw {
		t.Fatal("seccomp seen in a trace without it")
	}
	if _, _, err := traceNames(strings.NewReader("1 seccomp(1)\n1 Unknown syscall 4999\n"), sysnum(t)); err == nil {
		t.Fatal("unknown number without a name accepted")
	}
}

func testLists() lists {
	return lists{
		Allow:   []string{"getpid", "write"},
		Reserve: []reserveEntry{{"exit_group", groupRuntime, "runtime/sys.s", "r"}, {"mmap", groupRuntime, "runtime/sys.s", "r"}},
		NoSys:   []noSysEntry{{"clone3", "r"}},
		// 4005 is missing between read/write and close: a hole of one number
		Sysnum: map[string]uint32{"getpid": 4020, "write": 4004, "exit_group": 4246, "mmap": 4090, "read": 4003, "clone3": 4435,
			"close": 4006},
	}
}

// A3-R12: a traced call outside allow+reserve and a stale allow entry both fail; reserve
// names need not be traced.
func TestDrift(t *testing.T) {
	l := testLists()
	if p := drift(l, map[string]bool{"getpid": true, "write": true}); len(p) != 0 {
		t.Fatal(p)
	}
	if p := drift(l, map[string]bool{"getpid": true, "write": true, "read": true}); len(p) != 1 || !strings.Contains(p[0], "read") {
		t.Fatal("missing name not caught:", p)
	}
	if p := drift(l, map[string]bool{"getpid": true}); len(p) != 1 || !strings.Contains(p[0], "stale") {
		t.Fatal("stale name not caught:", p)
	}
}

// Names in both files, or without a number, are refused.
func TestConsistent(t *testing.T) {
	l := testLists()
	l.Allow = append(l.Allow, "mmap")
	if l.consistent() == nil {
		t.Error("name in allow and reserve accepted")
	}
	l = testLists()
	l.Allow = []string{"getpid", "nosuchcall"}
	if l.consistent() == nil {
		t.Error("name without number accepted")
	}
	l = testLists()
	l.NoSys = []noSysEntry{{"write", "r"}}
	if l.consistent() == nil {
		t.Error("name allowed and answered ENOSYS accepted")
	}
	l = testLists()
	l.NoSys = []noSysEntry{{"nosuchcall", "r"}}
	if l.consistent() == nil {
		t.Error("ENOSYS name without number accepted")
	}
}

// M2: the ranges are exactly the numbers of the table, and the generated file carries the
// ENOSYS list and the ranges. The fixture has neighbours (4003, 4004) and a hole of one number
// (4005): neighbours are one range, and no range reaches across the hole.
func TestGenerateRanges(t *testing.T) {
	l := testLists()
	got := fmt.Sprint(l.knownRanges())
	if want := "[[4003 4004] [4006 4006] [4020 4020] [4090 4090] [4246 4246] [4435 4435]]"; got != want {
		t.Fatalf("ranges %s, want %s", got, want)
	}
	for _, r := range l.knownRanges() {
		if r[0] <= 4005 && 4005 <= r[1] {
			t.Fatalf("range %v holds 4005, which the table lacks", r)
		}
	}
	src := string(generate(l))
	for _, want := range []string{"func noSysList() []uint32 {\n\treturn []uint32{\n\t\t4435, // clone3\n", "\t\t{4003, 4004},\n\t\t{4006, 4006},\n\t\t{4020, 4020},\n", "\t\t4246, // exit_group\n"} {
		if !strings.Contains(src, want) {
			t.Errorf("generated file lacks %q:\n%s", want, src)
		}
	}
	if _, err := parseNoSys(strings.NewReader("clone3\tfallback\n")); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"clone3\n", "clone3\t \n", "Clone3\tr\n", "clone3\tr\nclone3\tr\n"} {
		if _, err := parseNoSys(strings.NewReader(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

// A3-R14: every reserve line needs a known group, a source and a reason.
func TestReserveParse(t *testing.T) {
	good := "# c\nmmap\truntime\truntime/sys_linux_mipsx.s\tSYS_mmap\n"
	if _, err := parseReserve(strings.NewReader(good)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"mmap\truntime\ts\t \n", "mmap\truntime\ts\n", "mmap\truntime\t \tr\n", "mmap\truntime\ta b\tr\n",
		"mmap\tother\ts\tx\n", "mmap\ttwin\ts\tx\n", "mmap\truntime\ts\tx\nmmap\truntime\ts\ty\n", "MMAP\truntime\ts\tx\n"} {
		if _, err := parseReserve(strings.NewReader(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if _, err := parseAllow(strings.NewReader("write\nread\n")); err == nil {
		t.Error("unsorted allow accepted")
	}
}

// A3-R13 and the committed files: check passes on the tree, and fails on a hand edit of the
// generated file.
func TestCommittedFiles(t *testing.T) {
	var out strings.Builder
	if err := cmdCheck(options{dir: sandboxDir}, &out); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for _, f := range []string{allowFile, reserveFile, noSysFile, sysnumFile, genFile} {
		b, err := readFile(filepath.Join(sandboxDir, f))
		if err != nil {
			t.Fatal(err)
		}
		if f == genFile {
			b = []byte(strings.Replace(string(b), "4003, // read", "4026, // read", 1))
		}
		if err := writeFile(filepath.Join(dir, f), b); err != nil {
			t.Fatal(err)
		}
	}
	if err := cmdCheck(options{dir: dir}, &out); err == nil || !strings.Contains(err.Error(), "not what seccompgen gen writes") {
		t.Fatalf("hand edit not caught: %v", err)
	}
}

// A3-R42: the runtime group equals the SYS_ names; a removed or an added name fails.
func TestRuntimeDiff(t *testing.T) {
	l := testLists()
	if p := runtimeDiff(l, map[string]bool{"exit_group": true, "mmap": true}); len(p) != 0 {
		t.Fatal(p)
	}
	if p := runtimeDiff(l, map[string]bool{"exit_group": true, "mmap": true, "mincore": true}); len(p) != 1 {
		t.Fatal("new runtime name not caught", p)
	}
	if p := runtimeDiff(l, map[string]bool{"exit_group": true}); len(p) != 1 {
		t.Fatal("dropped runtime name not caught", p)
	}
	names, err := asmNames(strings.NewReader("#define SYS_mmap\t\t4090\n\tSYS_EPOLL_CTL     = 4249\n// SYS_x\n"))
	if err != nil || len(names) != 2 || !names["mmap"] || !names["epoll_ctl"] {
		t.Fatal(names, err)
	}
}

func FuzzTraceNames(f *testing.F) {
	f.Add(recorded)
	f.Add("1 seccomp(\n12 Unknown syscall 4003\n")
	f.Add("0 a(0 b(")
	m := map[string]uint32{"read": 4003}
	f.Fuzz(func(t *testing.T, s string) {
		names, _, err := traceNames(strings.NewReader(s), m)
		if err != nil {
			return
		}
		for n := range names {
			if !validName(n) {
				t.Fatalf("invalid name %q", n)
			}
		}
	})
}
