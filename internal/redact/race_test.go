//go:build race

package redact_test

// raceEnabled: under the race detector sync.Pool drops items on purpose, so Scrub's scratch is
// allocated again now and then and the allocation count of T-10 does not apply.
const raceEnabled = true
