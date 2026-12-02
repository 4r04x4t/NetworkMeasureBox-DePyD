package main

import (
	"strings"
	"testing"
)

// P-10a-1: the architectures with lists, their file names and their number ranges. The zero
// target is the router's mips, so every older caller reads the files it read before.
func TestTargets(t *testing.T) {
	for name, want := range map[string]string{"": "mips", "mips": "mips", "amd64": "amd64", "arm64": "arm64", "arm": "arm"} {
		tg, ok := targetOf(name)
		if !ok || tg.arch() != want {
			t.Errorf("targetOf(%q) = %q, %v", name, tg.arch(), ok)
		}
	}
	for _, bad := range []string{"mipsle", "386", "riscv64", "AMD64", "arm ", "../arm"} {
		if _, ok := targetOf(bad); ok {
			t.Errorf("targetOf(%q) accepted", bad)
		}
	}
	if (target{}).file(allowFile) != allowFile || (target{}).file(genFile) != genFile || (target{}).unusedFile() != "" {
		t.Error("the zero target does not name the router's files")
	}
	arm, _ := targetOf("arm")
	if arm.file(allowFile) != "allow_linux_arm.txt" || arm.file(genFile) != "zallow_linux_arm.go" ||
		arm.file(sysnumFile) != "sysnum_linux_arm.txt" || arm.unusedFile() != "runtime_unused_linux_arm.txt" {
		t.Errorf("arm files: %s %s %s %s", arm.file(allowFile), arm.file(genFile), arm.file(sysnumFile), arm.unusedFile())
	}
}

// The numbers of a table must lie in the architecture's range: an o32 number is not a number of
// the general tables, an x32-only number (512 and up) cannot be written into one, and a general
// number is not an o32 number.
func TestSysnumRanges(t *testing.T) {
	amd64, _ := targetOf("amd64")
	if m, err := parseSysnumFor(strings.NewReader("read\t0\nfile_setattr\t469\n"), amd64); err != nil || m["read"] != 0 || m["file_setattr"] != 469 {
		t.Fatal(m, err)
	}
	for _, bad := range []string{"read\t4003\n", "x32_rt_sigaction\t512\n", "getpid\t1073741863\n", "read\t-1\n"} {
		if _, err := parseSysnumFor(strings.NewReader(bad), amd64); err == nil {
			t.Errorf("amd64 table accepted %q", bad)
		}
	}
	if _, err := parseSysnum(strings.NewReader("read\t0\n")); err == nil {
		t.Error("the o32 table accepted the number 0")
	}
}

// The committed files of the three general architectures: check passes on the tree (lists
// consistent, generated files exactly what gen writes), as TestCommittedFiles shows for mips.
func TestGeneralCommittedFiles(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64", "arm"} {
		tg, _ := targetOf(arch)
		var out strings.Builder
		if err := cmdCheck(options{dir: sandboxDir, t: tg}, &out); err != nil {
			t.Errorf("%s: %v", arch, err)
		}
		l, err := readListsFor(sandboxDir, tg)
		if err != nil {
			t.Fatal(err)
		}
		if len(l.Unused) == 0 || len(l.Allow) == 0 {
			t.Errorf("%s: %d unused runtime names, %d allow names", arch, len(l.Unused), len(l.Allow))
		}
		for _, e := range l.Reserve {
			if e.Group == groupSyscall {
				t.Errorf("%s: %s is in the group syscall, which has no proof without the scan of the linked code", arch, e.Name)
			}
		}
		src := string(generate(l))
		if !strings.Contains(src, "from allow_linux_"+arch+".txt") || !strings.Contains(src, "the linux/"+arch+" numbers") {
			t.Errorf("%s: the generated file does not name its architecture", arch)
		}
	}
}

// The command line: an unknown architecture is a usage error, and the scan of linked code and
// its check exist for mips only.
func TestArchOption(t *testing.T) {
	for _, args := range [][]string{
		{"check", "-arch", "sparc", "-dir", sandboxDir},
		{"scan", "-arch", "amd64", "-bin", "x"},
		{"linked", "-arch", "arm64", "-dir", sandboxDir, "-sites", "x"},
	} {
		var out, errOut strings.Builder
		if code := run(args, &out, &errOut); code != exitUsage {
			t.Errorf("%q: exit %d, want the usage error", args, code)
		}
	}
	var out, errOut strings.Builder
	if code := run([]string{"check", "-arch", "arm64", "-dir", sandboxDir}, &out, &errOut); code != exitOK {
		t.Errorf("check -arch arm64: exit %d, %s", code, errOut.String())
	}
}

// The runtime names left out: a listed name is taken out of the set the runtime group must
// equal; a listed name the toolchain's files do not define is a problem. And go1.27.4's
// misspelled SYS_setittimer is read as setitimer.
func TestDropUnusedAndRespell(t *testing.T) {
	l := lists{T: target{name: "amd64"}, Unused: []noSysEntry{{"arch_prctl", "r"}, {"faccessat", "r"}}}
	sys := map[string]bool{"mmap": true, "arch_prctl": true, "faccessat": true}
	if p := dropUnused(l, sys, map[string]bool{"mmap": true, "arch_prctl": true, "faccessat": true}); len(p) != 0 || len(sys) != 1 || !sys["mmap"] {
		t.Fatal(p, sys)
	}
	if p := dropUnused(l, map[string]bool{}, map[string]bool{"arch_prctl": true}); len(p) != 1 || !strings.Contains(p[0], "faccessat") {
		t.Fatalf("a stale line was not reported: %v", p)
	}
	names, err := asmNames(strings.NewReader("#define SYS_setittimer\t\t38\n#define SYS_mmap 9\n"))
	if err != nil {
		t.Fatal(err)
	}
	respell(names)
	if names["setittimer"] || !names["setitimer"] || !names["mmap"] || len(names) != 2 {
		t.Fatal(names)
	}
}
