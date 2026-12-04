//go:build !router && !(amd64 || arm64)

package maint

// typeOf is v in the 32-bit statfs fields (the magic wraps as the kernel's does).
func typeOf(v int64) int32 { return int32(v) } // #nosec G115 -- a test magic
