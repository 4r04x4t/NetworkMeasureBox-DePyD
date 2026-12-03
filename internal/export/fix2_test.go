package export

import (
	"io"
	"strings"
	"testing"
)

// TestFix2_SmallRowBufferIsKept is the other side of the maxRowKeep rule (brief R-02 13.1):
// a row buffer at or under the limit is reused between rows.
func TestFix2_SmallRowBufferIsKept(t *testing.T) {
	w := NewWriter(io.Discard, Plain())
	w.Text(strings.Repeat("a", 1024))
	w.EndRow()
	if c := cap(w.row); c == 0 || c > maxRowKeep {
		t.Fatalf("row buffer cap %d after a small row; want kept (0 < cap <= %d)", c, maxRowKeep)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
}
