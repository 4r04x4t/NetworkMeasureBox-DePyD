//go:build linux && (mips || mipsle)

package kernrand

// linux/mips and mipsle (o32, the router build is big-endian): getrandom is 4353 in the kernel's
// syscall_o32.tbl (v5.10.221), the number internal/sandbox/sysnum_linux_mips.txt has and the
// router's seccomp filter allows.
const sysGetrandom = 4353
