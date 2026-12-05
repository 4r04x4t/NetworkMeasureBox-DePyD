//go:build !router

// Package llmbundle makes the "Summary for AI" (package LLMB; Python's nmb/report/llm_bundle.py):
// one Markdown file that a person pastes into an AI helper to find why a line is slow or drops.
//
// The bundle is put together from small collectors. Each one has its own time limit and output
// bound, and one that cannot read its source writes "not available: <reason>" in its section
// instead of failing the whole file. Passive collectors read files of /proc and /sys, the history
// database and the settings; the active ones (MTR, path MTU, STUN, DNS) send packets and run
// only when the owner asks for a fresh bundle (Options.Fresh), all at once under one deadline.
// No collector starts a program: the active probes are the daemon's own sockets (the
// traceroute's datagram prober, a UDP socket, an ICMP echo socket).
//
// The whole text goes through the redact package's LLM profile with the settings' personal and
// secret values as needles (fail closed: without a scrubber nothing is made); public addresses
// are masked, MAC addresses replaced by stable pseudonyms, tokens and passwords never appear.
package llmbundle
