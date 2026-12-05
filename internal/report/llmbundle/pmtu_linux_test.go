//go:build linux && !router

package llmbundle

import (
	"encoding/binary"
	"syscall"
	"testing"
)

func extErr(errno uint32, origin byte, info uint32) []byte {
	b := make([]byte, extErrLen)
	binary.NativeEndian.PutUint32(b, errno)
	b[extOrigin] = origin
	binary.NativeEndian.PutUint32(b[extInfo:], info)
	return b
}

func TestMTUOfExtErr(t *testing.T) {
	if mtuOfExtErr(extErr(uint32(syscall.EMSGSIZE), originICMP4, 1492)) != 1492 {
		t.Fatal("frag needed not read")
	}
	for _, b := range [][]byte{extErr(uint32(syscall.EHOSTUNREACH), originICMP4, 1492), extErr(uint32(syscall.EMSGSIZE), 9, 1492),
		extErr(uint32(syscall.EMSGSIZE), originICMP4, 10), {1, 2}} {
		if mtuOfExtErr(b) != 0 {
			t.Fatalf("%v taken", b)
		}
	}
}

func FuzzMTUOfExtErr(f *testing.F) {
	f.Add(extErr(uint32(syscall.EMSGSIZE), originICMP4, 1492))
	f.Fuzz(func(t *testing.T, b []byte) {
		if m := mtuOfExtErr(b); m != 0 && (m < smallPayload+ipHeader+icmpHeader || m > fullMTU*64) {
			t.Fatalf("%d", m)
		}
	})
}
