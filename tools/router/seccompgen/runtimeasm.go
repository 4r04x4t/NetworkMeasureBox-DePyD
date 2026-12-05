package main

import (
	"bufio"
	"io"
	"strings"
)

// respell puts a name the toolchain's file misspells under the kernel's name: go1.27.4
// runtime/sys_linux_amd64.s defines SYS_setittimer (38) for runtime.setitimer.
func respell(names map[string]bool) {
	const wrong, right = "setittimer", "setitimer"
	if names[wrong] {
		delete(names, wrong)
		names[right] = true
	}
}

// asmNames returns the system call names a runtime source file defines: "#define SYS_name N" in
// runtime/sys_linux_mipsx.s and "SYS_NAME = N" in internal/runtime/syscall/linux/defs_linux_mipsx.go.
func asmNames(r io.Reader) (map[string]bool, error) {
	out := map[string]bool{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		switch {
		case len(f) >= 3 && f[0] == "#define" && strings.HasPrefix(f[1], "SYS_"):
			out[strings.TrimPrefix(f[1], "SYS_")] = true
		case len(f) >= 3 && strings.HasPrefix(f[0], "SYS_") && f[1] == "=":
			out[strings.ToLower(strings.TrimPrefix(f[0], "SYS_"))] = true
		}
	}
	return out, sc.Err()
}
