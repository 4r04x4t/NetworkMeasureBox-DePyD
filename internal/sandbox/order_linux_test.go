//go:build linux && (mips || mipsle || amd64 || arm64 || arm)

package sandbox

import (
	"encoding/binary"
	"testing"
)

// The arch constant of this build says the byte order this machine really has: argLow takes
// the layout of struct seccomp_data from it.
func TestArchByteOrder(t *testing.T) {
	hostLE := binary.NativeEndian.Uint16([]byte{1, 0}) == 1
	if archLE := uint32(auditArch)&auditArchLE != 0; archLE != hostLE {
		t.Fatalf("auditArch %#x little-endian %v, host little-endian %v", auditArch, archLE, hostLE)
	}
}
