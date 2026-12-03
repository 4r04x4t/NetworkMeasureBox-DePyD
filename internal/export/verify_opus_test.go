package export

import (
	"io"
	"strings"
	"testing"
)

// TestVerifyOpus_LargeRowBufferIsLetGo checks the fix-round-1 claim that a row buffer over
// maxRowKeep is not kept between rows (brief R-02 13.1, cell rule).
func TestVerifyOpus_LargeRowBufferIsLetGo(t *testing.T) {
	w := NewWriter(io.Discard, Plain())
	big := strings.Repeat("\"", maxCellBytes)
	for range 8 {
		w.Text(big)
	}
	w.EndRow()
	if c := cap(w.row); c > maxRowKeep {
		t.Fatalf("row buffer of %d bytes kept after a large row; limit %d", c, maxRowKeep)
	}
	w.Text("x")
	w.EndRow()
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
}
