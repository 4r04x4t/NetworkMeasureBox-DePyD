//go:build linux && (mips || mipsle || amd64 || arm64 || arm)

package kernrand

import (
	"bytes"
	"testing"
)

// The real call with this architecture's number (a wrong number answers ENOSYS, or is another
// call that fills nothing): two reads of 16 bytes succeed, differ, and neither is left as it
// was. Also for a length that is no multiple of the word size and for one above 256 bytes,
// where the kernel may answer short.
func TestReadKernel(t *testing.T) {
	a, b := make([]byte, 16), make([]byte, 16)
	if err := Read(a); err != nil {
		t.Fatal(err)
	}
	if err := Read(b); err != nil {
		t.Fatal(err)
	}
	zero := make([]byte, 16)
	if bytes.Equal(a, zero) || bytes.Equal(b, zero) || bytes.Equal(a, b) {
		t.Fatalf("reads %x and %x: not two different random values", a, b)
	}
	for _, n := range []int{1, 7, 4097} {
		p := bytes.Repeat([]byte{0xA5}, n+2)
		if err := Read(p[1 : n+1]); err != nil {
			t.Fatalf("%d bytes: %v", n, err)
		}
		if p[0] != 0xA5 || p[n+1] != 0xA5 {
			t.Fatalf("%d bytes: the call wrote outside its buffer", n)
		}
	}
	if err := Read(nil); err != nil {
		t.Fatalf("empty read: %v", err)
	}
}
