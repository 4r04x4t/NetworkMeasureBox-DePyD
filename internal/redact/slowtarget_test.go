//go:build mips || mipsle

package redact_test

// slowTarget: the tests run on a mips CPU, which in this project is qemu-mips-static on the PC
// (router:test, about 60 to 100 times slower than the PC for the long-line tests) or the router
// itself (the TL-WR1043ND v1: a 400 MHz MIPS 24Kc). A build tag, not a file suffix: _mips would leave out mipsle. The long-line tests then run a sample of their cases (helpers_test.go:
// longProfiles, stride, smallChunks); every other architecture runs them all.
const slowTarget = true
