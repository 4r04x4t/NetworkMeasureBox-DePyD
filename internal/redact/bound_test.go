package redact

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

// 4.11, T-10 (C-04b-1, second round): a Writer holds at most one segment of a line with blocks
// and one of input, whatever the stream does: a block that never ends, and a line of megabytes
// on which block follows block.
func TestWriterMemoryIsBounded(t *testing.T) {
	const label = "EC " + privateKey
	const begin, end = pemBeginPrefix + label + pemDashes, pemEndPrefix + label + pemDashes
	unit := "token=" + begin + "\nBODYLINE7\n" + end + "value77 " + strings.Repeat("f", 400) + " "
	streams := map[string]string{
		"block that never ends": strings.Repeat("p", 60000) + " token=ab " + begin + "\n" + strings.Repeat("BODYLINE7 0123456789 lorem ipsum\n", 4<<20/33),
		"one line of blocks":    "a " + strings.Repeat(unit, 4<<20/len(unit)) + "\n",
	}
	for name, in := range streams {
		s, err := BuildScrubber(ProfileLog, nil)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		w := NewWriter(&out, s)
		seg := w.e.segment()
		for rest := in; len(rest) > 0; {
			n := min(1000, len(rest))
			if _, err := io.WriteString(w, rest[:n]); err != nil {
				t.Fatal(err)
			}
			rest = rest[n:]
			if len(w.e.hold) > seg {
				t.Fatalf("%s: %d bytes are held, the segment is %d", name, len(w.e.hold), seg)
			}
		}
		for what, c := range map[string]int{"hold": cap(w.e.hold), "in": cap(w.in), "out": cap(w.e.out), "view": cap(w.e.view)} {
			if c > 4*seg {
				t.Errorf("%s: buffer %s has grown to %d bytes (segment %d)", name, what, c, seg)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(out.Bytes(), []byte("value77")) || bytes.Contains(out.Bytes(), []byte("BODYLINE7")) {
			t.Errorf("%s: clear text in the output", name)
		}
	}
}
