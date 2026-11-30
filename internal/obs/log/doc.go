// Package log is the structured log of every component (F-04c 3.6 at 11f8cd9; brief C-03
// sections 3.1-3.7, part C-03b): the line of F-04c 3.6.1 with its own encoder and the length
// rules, the per-component Logger with typed fields, the scrubber hook that fails closed, repeat
// suppression, the run-time level per component with its end time, the RAM ring of each process
// with its two queues, and the sinks (supervisor stream, log file with its rotation budget,
// persistent tail), the log purge and the log verbs of the local IPC.
//
// There is no global logger: P-10's wiring builds one Core per process with its Clock, its
// paths and the scrubber of C-04 and hands each component its Logger (clean code: no hidden
// state). A logging call never blocks on a sink and never fails: a slow or failing sink drops
// lines and counts them (F-04c 3.1 point 8).
//
// The encoder is the package's own, not encoding/json or log/slog: the key order of F-04c 3.6.1,
// no HTML escaping and the encoded-byte limits of brief 3.1.9 must be byte-identical in both code
// bases (roadmap 6B.8).
package log
