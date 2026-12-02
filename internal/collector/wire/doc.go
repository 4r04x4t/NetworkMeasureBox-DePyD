// Package wire is protocol 1 of the collector as bytes (brief S-13 sections 4, 5.1, 5.2 and 5.8;
// contract spec/api/collector.json): the bounded scanner that reads a request body from a box,
// the typed decoders of the /api/ingest and /api/poll bodies, the strict box id rule, the answer
// writers and the fixed error texts.
//
// Every body is hostile input from the internet. The package does no I/O, holds no state
// between bodies and never uses encoding/json on a request body. A body is read in two steps:
// Parse makes one validating pass over the whole body, after which no later step can refuse it;
// the lists are then decoded row by row through iterators, so never more than one decoded row
// is held beside the body. An iterator belongs to the body it was made for: after its last row
// the server asks Complete, which is true only when every element the validating pass counted
// was passed (rows read plus rows skipped equal Stats.Elements); it is false when the body or
// the decoder was changed under the iterator, and the server then stores nothing of the body.
// Options.NowMs, the server's clock, must be set: without it every body is refused with
// RefInternal.
//
// Bounds, for a body of n bytes (bound_test.go, BenchmarkIngest8MiB):
//
//   - Memory. A decoder is one object of fixed size that a server keeps per decode slot and
//     uses again: an Ingest is 39,200 bytes and a Poll 38,760 where pointers have 64 bits,
//     35,772 and 35,476 where they have 32 (TestDecoderSizes). Reading a body with it
//     allocates the box id text (at most 40 bytes) and nothing else, whatever the body holds,
//     with one exception: 48 bytes, freed at once, each time a number text of 33 to 40 bytes
//     in a real member is converted (twice per number, so less than 3n bytes in all and never
//     more than 48 live). The report text is copied out once, at most MaxMarkdown bytes.
//   - Time. Every byte is read a bounded number of times (the validating pass, the row pass, a
//     correction's value once more in each, and a member name against at most 32 names of at
//     most 64 bytes), so the time is linear in n. The scanner counts its own work (one for
//     each byte stepped over or compared, each token, member and element): reading a body and
//     all its rows is never more than workPerByte times n plus workFixed, which the tests hold
//     for every vector, every hostile family and every fuzz input (TestWorkIsLinear).
//   - Stack. Recursion happens only in values that are skipped, at most 8 frames deep.
//   - No input makes the package panic or read past the body.
//
// The rules are written so that a second code base can follow them one by one: spec/api/
// collector.json lists them (member "rules") and spec/vectors/collector holds the vectors.
package wire
