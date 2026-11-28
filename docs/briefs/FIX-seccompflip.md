# FIX-seccompflip: stable function-value rule in seccompgen scan

Problem: `router:seccomp-drift` flipped (sixth time on int/2 8d718a3) with
"? in internal/runtime/syscall/linux.Syscall6 issues a system call whose number is not a constant".

Cause (measured on int/2 8d718a3, shipped nmbd): scan.go addData reported a stub as a
function value when any aligned word of a loaded data section equalled the stub's address.
The only words equal to Syscall6's address (0x287a4) were in `.go.type`, at the `str`
field (a nameOff) of two type descriptors. Type descriptors hold 32-bit offsets (nameOff,
typeOff, textOff); their absolute words point at descriptors, GC masks and `.go.func`
funcvals, never at code. Whether an offset equals a stub address depends on layout: the flip.

Rule: `.go.type` is read as an offset table, like `.gopclntab` (scan.go `offsetTable`).
Every other loaded data section (.rodata, .go.func, .noptrdata, .data, ...) is still searched,
so a real function value of a stub (a funcval in .go.func, an itab, a func variable) is
still a "?" site. No allow-list line is added; the seccomp profile and
linked_refused_linux_mips.txt are unchanged.

Test: scan_test.go TestScanFuncValueSections (fails without the rule).
