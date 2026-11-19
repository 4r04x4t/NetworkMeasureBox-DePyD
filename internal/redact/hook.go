package redact

// Masker is the runner's masker form (F-06a's fakeexec.WithMasker and the real runner until
// B-6, O-F04-456): the stderr of a failed tool through the scrubber. C-03's hook needs no
// adapter: *Scrubber and *Live have its two methods, Scrub and RefusedName.
func Masker(s Scrubbing) func([]byte) []byte {
	return func(b []byte) []byte { return s.Scrub(nil, b) }
}
