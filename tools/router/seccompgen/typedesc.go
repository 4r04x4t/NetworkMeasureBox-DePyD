package main

import (
	"debug/elf"
	"encoding/binary"
	"unicode/utf8"
)

// typeStrField (FIX-seccompflip round 2): whether the word at off of the type section
// (.go.type) is proven to be the Str field (a nameOff) of a type descriptor. Only such a word
// is not read as a function value; every other word of .go.type is, because go1.27 puts the
// itabs there and an itab's Fun entries are absolute code addresses. The proof is the layout
// of internal/abi.Type on a 32-bit target (go1.27.4 internal/abi/type.go):
//
//	off-24 Size_  off-20 PtrBytes  off-16 Hash  off-12 TFlag Align_ FieldAlign_ Kind_
//	off-8  Equal  off-4  GCData    off    Str (nameOff)  off+4 PtrToThis (typeOff)
//
// and of internal/abi.Name at the section start plus Str: a flags byte, a varint length and
// that many bytes of UTF-8. Every field must hold a value the toolchain writes; anything else
// is unsure, and unsure is a function value (the gate fails closed). An offset that happens
// to equal a stub's address made the step flip with the link layout six times.
const (
	typeStrOff      = 24 // from the descriptor start to Str
	typeKindMask    = 0x1f
	typeKindMax     = 26 // abi.UnsafePointer
	nameFlagsKnown  = 0x0f
	typeAlignMax    = 8
	typeDescWordEnd = 8 // Str and PtrToThis
)

// dataRange is a loaded section's address range, for the pointer fields of a descriptor.
type dataRange struct {
	name   string
	lo, hi uint32
}

func typeStrField(data []byte, off int, order binary.ByteOrder, ranges []dataRange) bool {
	if off < typeStrOff || off+typeDescWordEnd > len(data) {
		return false
	}
	u := func(o int) uint32 { return order.Uint32(data[o:]) }
	start := off - typeStrOff
	size, ptrBytes := u(start), u(start+4)
	align, fieldAlign, kind := data[start+13], data[start+14], data[start+15]
	equal, gcdata, str, ptrToThis := u(start+16), u(start+20), u(off), u(off+4)
	switch {
	case ptrBytes > size, !alignOK(align), !alignOK(fieldAlign),
		kind&typeKindMask == 0, kind&typeKindMask > typeKindMax,
		equal != 0 && !inRange(equal, ranges, ".go.func"),
		gcdata != 0 && !inRange(gcdata, ranges, ""),
		ptrToThis >= uint32(len(data)): // #nosec G115 -- a section below 4 GiB
		return false
	}
	return abiName(data, str)
}

func alignOK(a byte) bool {
	return a != 0 && a <= typeAlignMax && a&(a-1) == 0
}

// inRange: v lies in a loaded section (the one named name, or any when name is empty).
func inRange(v uint32, ranges []dataRange, name string) bool {
	for _, r := range ranges {
		if (name == "" || r.name == name) && v >= r.lo && v < r.hi {
			return true
		}
	}
	return false
}

// abiName: an abi.Name starts at off of the type section.
func abiName(data []byte, off uint32) bool {
	if uint64(off) >= uint64(len(data)) || data[off]&^nameFlagsKnown != 0 {
		return false
	}
	n, k := binary.Uvarint(data[off+1:])
	if k <= 0 || n == 0 || uint64(off)+1+uint64(k)+n > uint64(len(data)) {
		return false
	}
	s := data[int(off)+1+k : int(off)+1+k+int(n)] // #nosec G115 -- bounded above
	for _, b := range s {
		if b == 0 {
			return false
		}
	}
	return utf8.Valid(s)
}

// loadedRanges lists the loaded sections' address ranges.
func loadedRanges(ef *elf.File) []dataRange {
	var out []dataRange
	for _, s := range ef.Sections {
		if s.Flags&elf.SHF_ALLOC != 0 && s.Addr+s.Size <= 1<<32-1 {
			out = append(out, dataRange{s.Name, uint32(s.Addr), uint32(s.Addr + s.Size)}) // #nosec G115 -- checked
		}
	}
	return out
}
