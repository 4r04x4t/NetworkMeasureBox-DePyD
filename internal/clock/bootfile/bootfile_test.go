package bootfile

import (
	"errors"
	"os"
	"testing"
	"time"
)

// A file that fails while it is read is unknown, and so is one longer than its bound.
type failingReader struct {
	chunks []string
	err    error
}

func (r *failingReader) Read(p []byte) (int, error) {
	if len(r.chunks) == 0 {
		return 0, r.err
	}
	n := copy(p, r.chunks[0])
	r.chunks = r.chunks[1:]
	return n, nil
}

func TestReadBounded(t *testing.T) {
	if got, ok := readBounded(&failingReader{chunks: []string{"ab", "cd"}}, 8); !ok || got != "abcd" {
		t.Errorf("two chunks: %q, %v", got, ok)
	}
	if got, ok := readBounded(&failingReader{chunks: []string{"abcd", "efgh", "i"}}, 8); ok || got != "" {
		t.Errorf("nine bytes with a bound of eight: %q, %v", got, ok)
	}
	if got, ok := readBounded(&failingReader{err: errors.New("gone")}, 8); ok || got != "" {
		t.Errorf("a reader that fails at once: %q, %v", got, ok)
	}
}

// LOGFIX item 4: where the kernel's files are hidden (ProcSubset=pid), the copies bound into the
// service's run folder give the boot id and the time since boot; with neither it stays unknown.
func TestServiceFallsBackToTheBoundCopies(t *testing.T) {
	dir := t.TempDir()
	id := "0123abcd-0000-4000-8000-000000000001"
	src := Either{Files{IDPath: dir + "/none", UptimePath: dir + "/none"},
		Files{IDPath: dir + "/" + BoundBootID, UptimePath: dir + "/" + BoundUptime}}
	if _, ok := src.BootID(); ok {
		t.Fatal("boot id known without a file")
	}
	if err := os.WriteFile(dir+"/"+BoundBootID, []byte(id+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/"+BoundUptime, []byte("12.34 1.00\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, ok := src.BootID(); !ok || got != id {
		t.Fatalf("boot id %q %v", got, ok)
	}
	if d, ok := src.Boottime(); !ok || d != 12340*time.Millisecond {
		t.Fatalf("boottime %v %v", d, ok)
	}
	if s := Service(dir); len(s) != 2 || s[0].IDPath != dir+"/"+BoundBootID || s[1].IDPath != KernelBootIDPath {
		t.Fatalf("Service: %+v", s)
	}
	if s := Service(""); len(s) != 1 {
		t.Fatalf("Service without a folder: %+v", s)
	}
}
