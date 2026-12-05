//go:build !router && !linux

package fastcom

import "syscall"

// smallRcvBuf: off Linux the listener keeps its buffer (uploads count written bytes there).
func smallRcvBuf(string, string, syscall.RawConn) error { return nil }
