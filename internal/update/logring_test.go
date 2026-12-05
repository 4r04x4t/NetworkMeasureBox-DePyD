//go:build !router

package update

import (
	"fmt"
	"nmb/internal/testbed/tier"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func line(i int, level string) string {
	return fmt.Sprintf(`{"time":"2026-12-04T09:00:00Z","level":%q,"comp":"update","event":"message","msg":"step %d"}`+"\n", level, i)
}

// TestLogRingBounded: the newest LogMaxLines are kept, filters work, garbage is skipped.
func TestLogRingBounded(t *testing.T) {
	dir := t.TempDir()
	r := &LogRing{Dir: dir}
	for i := range LogMaxLines + 20 {
		lv := "info"
		if i%10 == 0 {
			lv = "warn"
		}
		_, _ = r.Write([]byte(line(i, lv)))
	}
	_, _ = r.Write([]byte("not json\n"))
	pg, ok := TailLog(dir, "all", "", 500)
	if !ok || len(pg.Records) != LogMaxLines || !strings.Contains(string(pg.Records[0]), "step 20\"") {
		t.Fatalf("%v %d %s", ok, len(pg.Records), pg.Records[0])
	}
	pg, _ = TailLog(dir, "warn", "", 3)
	if len(pg.Records) != 3 || !pg.More || !strings.Contains(string(pg.Records[2]), "step 410\"") {
		t.Fatalf("warn %+v", pg)
	}
	pg, _ = TailLog(dir, "", `STEP 33"`, 0)
	if len(pg.Records) != 1 {
		t.Fatalf("q %+v", pg)
	}
	if fi, _ := os.Stat(filepath.Join(dir, LogName)); fi.Size() > LogMaxBytes || fi.Mode().Perm() != 0o644 {
		t.Fatalf("file %v", fi)
	}
	for _, bad := range [][3]string{{"nope", "", "1"}, {"", strings.Repeat("q", 65), "1"}, {"", "", "501"}} {
		n := 1
		if bad[2] == "501" {
			n = 501
		}
		if _, ok := TailLog(dir, bad[0], bad[1], n); ok {
			t.Errorf("%v taken", bad)
		}
	}
}

// TestLogRingNoFollow: a symlink or a FIFO planted by the folder's owner is not followed or
// opened blocking; the helper replaces the name with its own file.
func TestLogRingNoFollow(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(outside, []byte("keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, LogName)); err != nil {
		t.Fatal(err)
	}
	_, _ = (&LogRing{Dir: dir}).Write([]byte(line(1, "info")))
	if b, _ := os.ReadFile(outside); string(b) != "keep\n" { // #nosec G304 -- a test fixture path (the test's temp folder or a repository file)
		t.Fatalf("followed: %q", b)
	}
	if fi, err := os.Lstat(filepath.Join(dir, LogName)); err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("not replaced: %v %v", fi, err)
	}
	fifo := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(fifo, LogName), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		_, _ = (&LogRing{Dir: fifo}).Write([]byte(line(2, "info")))
		_, _ = TailLog(fifo, "", "", 0)
		close(done)
	}()
	select {
	case <-done:
	case <-tier.RealDeadline(t, 5*time.Second).Done():
		t.Fatal("blocked on a FIFO")
	}
}
