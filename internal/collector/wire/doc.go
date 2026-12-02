// Package wire is protocol 1 of the collector as bytes (brief S-13 sections 4, 5.1, 5.2 and 5.8;
// contract spec/api/collector.json): the bounded scanner that reads a request body from a box,
// the typed decoders of the /api/ingest and /api/poll bodies, the strict box id rule, the answer
// writers and the fixed error texts.
//
// Every body is hostile input from the internet. The package does no I/O, holds no state
// between bodies and never uses encoding/json on a request body. A body is read in two steps:
// Parse makes one validating pass over the whole body, after which no later step can refuse it;
// the lists are then decoded row by row through iterators, so never more than one decoded row
// is held beside the body.
//
// Bounds, for a body of n bytes (bound_test.go, BenchmarkIngest8MiB):
//
//   - Memory. A decoder (Ingest, Poll) is one object of fixed size, under 48 KiB, that a server
//     keeps per decode slot and uses again. Reading a body with it allocates the box id text
//     (at most 40 bytes) and nothing else, whatever the body holds, with one exception: 48
//     bytes, freed at once, each time a number text of 33 to 40 bytes in a real member is
//     converted (twice per number, so less than 3n bytes in all and never more than 48 live).
//     The report text is copied out once, at most MaxMarkdown bytes.
//   - Time. Every byte is read a bounded number of times (the validating pass, the row pass, a
//     correction's value once more in each, and a member name against at most 32 names of at
//     most 64 bytes), so the time is linear in n.
//   - Stack. Recursion happens only in values that are skipped, at most 8 frames deep.
//   - No input makes the package panic or read past the body.
//
// The rules are written so that a second code base can follow them one by one: spec/api/
// collector.json lists them (member "rules") and spec/vectors/collector holds the vectors.
package wire
