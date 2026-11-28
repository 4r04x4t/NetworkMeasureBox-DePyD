# FIX-seccompflip: stable function-value rule in seccompgen scan

Problem: `router:seccomp-drift` flipped (sixth time on int/2 8d718a3) with
"? in internal/runtime/syscall/linux.Syscall6 issues a system call whose number is not a constant".

Cause (measured on int/2 8d718a3, shipped nmbd): scan.go addData reported a stub as a
function value when any aligned word of a loaded data section equalled the stub's address.
The only words equal to Syscall6's address (0x287a4) were in `.go.type`, at the `str`
field (a nameOff) of two type descriptors. Type descriptors hold 32-bit offsets (nameOff,
typeOff, textOff); their absolute words point at descriptors, GC masks and `.go.func`
funcvals, never at code. Whether an offset equals a stub address depends on layout: the flip.

Round 1 rule (skip all of `.go.type`) was unsafe and is withdrawn: go1.27.4 links the itabs
into `.go.type` (its end, before `.go.func`), and an itab's Fun entries are absolute code
addresses; the verifier's interface program lost its "?" site.

Rule (round 2, typedesc.go `typeStrField`): every word of `.go.type` is still read as a
possible function value, except a word proven to be the Str field (nameOff) of an
internal/abi.Type descriptor (32-bit layout of go1.27.4): PtrBytes <= Size, Align and
FieldAlign 1/2/4/8, Kind 1..26, Equal 0 or in `.go.func`, GCData 0 or in a loaded section,
PtrToThis 0 or inside the section, and at section start + Str a well-formed abi.Name (known
flag bits, varint length, non-empty UTF-8 without NUL, inside the section). Anything not
proven is a function value (fails closed; a false "?" is red, never a hole). Other sections
are read as before. No allow-list line; profile and linked_refused_linux_mips.txt unchanged.
Other offset fields (uncommon type methods' Mtyp/Ifn/Tfn, typeOffs) are not skipped: if one
ever equals a stub address the gate goes red again, and the rule can be extended structurally.

Test: scan_test.go TestScanFuncValueSections: Str field with a name -> no site; itab Fun[0],
Str without a name, alignment 3, kind 0, bare word -> "?" site; .go.func, .rodata,
.noptrdata, .data -> "?" site. Fails with the original scan and with the round 1 rule.

Known fault (pre-existing, not fixed here; found by the round 1 verifier): a method reached
only through reflect (Value.Method(i).Call, MethodByName) is called through the textOff of its
type's method table, which the scan does not read as a call, so a non-constant number in that
method is not reported (programs refl, refl0 of the verifier: no "?" site in old or new scan).
