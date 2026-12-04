//go:build !router

package iperfsrv

import (
	"syscall"
	"time"
)

// ProcessCPU is the process's user and system CPU time so far (getrusage RUSAGE_SELF).
func ProcessCPU() (user, sys time.Duration) {
	var ru syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &ru) != nil {
		return 0, 0
	}
	return time.Duration(ru.Utime.Nano()), time.Duration(ru.Stime.Nano())
}
