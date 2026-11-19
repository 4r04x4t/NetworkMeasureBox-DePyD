// Package redact is the one secret-masking implementation of NMB (brief C-04, part C-04a): the
// scrubber of free text (needles, URL userinfo, query parameters, path tokens, pairs, token
// shapes, e-mail addresses, control characters), the MAC pseudonym and the address rules of the
// four profiles, the streaming Writer, the component's Live scrubber with its withheld state,
// the in-process scrub Service, the argv guard, ErrText and the presence flags.
//
// The package holds no globals except constant tables, uses no regular expression at run time
// and no cgo. A *Scrubber is immutable and safe for concurrent use; a Writer is used by one
// goroutine. No error text, event reason or test failure of this package carries a value it
// masks.
package redact
