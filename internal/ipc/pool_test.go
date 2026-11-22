package ipc

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

// RT-1043b6: a frame reader back from the pool reads only its new connection: a frame the
// earlier connection had sent but nobody read, and its line buffer, are gone.
func TestPooledReaderReadsOnlyItsConnection(t *testing.T) {
	var rp readerPool
	fr := rp.get(strings.NewReader("{\"a\":1}\n{\"left\":\"behind\"}\n"))
	if line, err := fr.next(DefaultMaxFrame); err != nil || string(line) != "{\"a\":1}\n" {
		t.Fatalf("first frame %q, %v", line, err)
	}
	rp.put(fr)
	again := rp.get(strings.NewReader("{\"b\":2}\n"))
	line, err := again.next(DefaultMaxFrame)
	if err != nil || string(line) != "{\"b\":2}\n" {
		t.Fatalf("frame of the new connection %q, %v", line, err)
	}
	if _, err := again.next(DefaultMaxFrame); !errors.Is(err, io.EOF) {
		t.Fatalf("after the new connection's only frame: %v, want EOF", err)
	}
}

// RT-1043b6: a reader that took a frame larger than DefaultMaxFrame does not keep that buffer in
// the pool.
func TestPooledReaderDropsLargeBuffer(t *testing.T) {
	var rp readerPool
	big := append(bytes.Repeat([]byte("x"), 2*DefaultMaxFrame), '\n')
	fr := rp.get(bytes.NewReader(big))
	if line, err := fr.next(MaxFrameLimit); err != nil || len(line) != len(big) {
		t.Fatalf("large frame: %d bytes, %v", len(line), err)
	}
	rp.put(fr)
	if cap(fr.buf) != 0 {
		t.Fatalf("the pooled reader keeps a buffer of %d bytes", cap(fr.buf))
	}
}
