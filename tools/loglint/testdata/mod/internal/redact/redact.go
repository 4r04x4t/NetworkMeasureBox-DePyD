// Package redact stands in for C-04's scrubber, the one place an implementation is allowed.
package redact

// Live is the stand-in.
type Live struct{}

// Scrub is the stand-in.
func (Live) Scrub(dst, src []byte) []byte { return dst }

// RefusedName is the stand-in.
func (Live) RefusedName(string) bool { return true }
