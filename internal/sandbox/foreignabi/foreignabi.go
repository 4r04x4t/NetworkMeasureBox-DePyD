// Package foreignabi is a test helper of internal/sandbox (package P-10a-1, fix round 2,
// finding F3-no-real-kernel-arch-kill-test), never imported by a program: it makes one system
// call through another ABI than the process's own, so that a test can see on a real kernel
// that the general build's filter ends the whole process for it (SECCOMP_RET_KILL_PROCESS on
// an arch mismatch).
//
// Only linux/amd64 has such an entry a user program can reach: "int $0x80" enters the kernel's
// 32-bit i386 table (AUDIT_ARCH_I386) from a 64-bit process. An arm64 program has no
// instruction that enters the AArch32 table, and an arm (EABI) program only its own table, so
// on those architectures Available is false and the kill is tested on the interpreted filter
// only (TestGeneralOtherABIs).
package foreignabi

// I386Getpid is getpid's number in the i386 table.
const I386Getpid = 20
