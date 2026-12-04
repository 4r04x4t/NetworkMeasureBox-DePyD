//go:build !router && (amd64 || arm64)

package maint

// typeOf is v in the 64-bit statfs fields.

func typeOf(v int64) int64 { return v }
