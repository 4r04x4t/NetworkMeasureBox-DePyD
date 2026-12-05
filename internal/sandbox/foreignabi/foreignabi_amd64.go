package foreignabi

// Available means this architecture has a foreign entry (int $0x80).
const Available = true

// Int80 makes the i386 call nr with no arguments through "int $0x80" and gives the kernel's
// raw answer (a negative errno is an error). Under the general build's filter it does not
// return: the process is ended.
func Int80(nr uintptr) uintptr
