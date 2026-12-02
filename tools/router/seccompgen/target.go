package main

import "strings"

// target is the architecture whose lists the tool handles (package P-10a-1: the general build's
// amd64, arm64 and arm beside the router's mips). The zero value is mips, so that every caller
// and file name of the router's gate steps stays what it was.
type target struct{ name string }

// The architectures with an allow list. mips is the router (big-endian o32); the others are
// the general build (brief P-10a B1).
const (
	archMips  = "mips"
	archAMD64 = "amd64"
	archARM64 = "arm64"
	archARM   = "arm"
)

// targetOf: the target of a -arch value; ok false for a name without lists.
func targetOf(name string) (target, bool) {
	switch name {
	case "", archMips:
		return target{}, true
	case archAMD64, archARM64, archARM:
		return target{name: name}, true
	}
	return target{}, false
}

func (t target) arch() string {
	if t.name == "" {
		return archMips
	}
	return t.name
}

// router: the target the scan of linked programs exists for (scan.go, mips.go).
func (t target) router() bool { return t.arch() == archMips }

// file is the name of one of the committed files for this architecture, from its mips name.
func (t target) file(mipsName string) string {
	return strings.Replace(mipsName, "_"+archMips+".", "_"+t.arch()+".", 1)
}

// unusedFile names the file of runtime names the runtime group leaves out; the router has
// none (its runtime group is the toolchain's names taken whole, A3-R42).
func (t target) unusedFile() string {
	if t.router() {
		return ""
	}
	return "runtime_unused_linux_" + t.arch() + ".txt"
}

// The number ranges of the tables: o32 numbers are 4000 + the table number; the three others
// start at 0 and stay below 512 (v6.18: 469 is the highest). The x32 numbers of x86-64
// (512-547 and everything with __X32_SYSCALL_BIT) and ARM's private calls (0x0f0000 and up)
// are outside on purpose: a table cannot name them, so the filter cannot allow them.
const (
	o32First, o32Last         = 4000, 4999
	generalFirst, generalLast = 0, 511
)

func (t target) numbers() (lo, hi uint32) {
	if t.router() {
		return o32First, o32Last
	}
	return generalFirst, generalLast
}

// abi is how an error message names a number of this table ("... is not an o32 number").
func (t target) abi() string {
	if t.router() {
		return "an o32"
	}
	return "a linux/" + t.arch()
}

// numberWord is how the generated file names its numbers.
func (t target) numberWord() string {
	if t.router() {
		return "o32"
	}
	return "linux/" + t.arch()
}
