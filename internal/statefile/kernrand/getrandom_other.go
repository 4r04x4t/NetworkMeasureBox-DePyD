//go:build !linux || !(mips || mipsle || amd64 || arm64 || arm)

package kernrand

import "syscall"

// Every other target has no getrandom number here: the answer is ENOSYS, which Read returns as
// its error. Nothing weaker is read in its place.
func getrandom([]byte, uintptr) (int, syscall.Errno) { return 0, syscall.ENOSYS }
