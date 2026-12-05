//go:build linux

// Command probe is the harness's stand-in for the checker under nmb-addon-check@.service's
// sandbox (package P-09s; brief P-09 TestCheckerForbidden): it tries what the checker must not
// be able to do, under nmbd's own seccomp filter (installed first, as nmbd's entry does) and the unit, and prints one line per try, "<what> refused" or "<what> ALLOWED". It is built
// only by tools/addoncheck/harness.sh and is never installed.
package main

import (
	"fmt"
	"os"
	"syscall"

	"nmb/internal/sandbox"
)

func try(what string, err error) {
	if err != nil {
		fmt.Println(what, "refused")
		return
	}
	fmt.Println(what, "ALLOWED")
}

func main() {
	// nmbd's own filter first, as nmbd's entry does before --addon-check
	if _, err := sandbox.Require(sandbox.Install(sandbox.On)); err != nil {
		fmt.Println("sandbox not installed:", err)
		return
	}
	_, err := os.Open("/etc/hostname")
	try("open", err)
	_, err = syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	try("socket_inet", err)
	_, err = syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	try("socket_unix", err)
	err = syscall.Exec("/bin/true", []string{"true"}, nil)
	try("execve", err)
	try("write_file", os.WriteFile("/tmp/nmb-probe", []byte("x"), 0o600)) // #nosec G303 -- the probe expects the sandbox to refuse this write; nothing is kept
	try("mkdir", os.Mkdir("/var/tmp/nmb-probe", 0o700))
	_, _, e := syscall.RawSyscall(syscall.SYS_PTRACE, 0, 0, 0)
	if e == 0 {
		try("ptrace", nil)
	} else {
		try("ptrace", e)
	}
	fmt.Println("uid", os.Getuid())
}
