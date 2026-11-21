package kernrand

// linux/amd64: getrandom is 318 (arch/x86/entry/syscalls/syscall_64.tbl); Go's frozen syscall
// package has no name for it.
const sysGetrandom = 318
