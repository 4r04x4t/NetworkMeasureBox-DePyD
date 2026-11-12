package host

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// Guard gives a test that is not parallel its own empty HOME and TMPDIR and fails the test at
// cleanup when either is not empty (5.2.2 point 2). Go refuses t.Setenv in a parallel test; the
// guard reports that refusal as a test-bed error instead of letting the test pass unguarded.
// A t.TempDir made after the guard is removed before the guard checks (cleanups run last in,
// first out), so it does not count.
func Guard(t testing.TB) {
	t.Helper()
	base, err := os.MkdirTemp(os.TempDir(), "g")
	if err != nil {
		t.Fatalf("host.Guard: making the test's folders: %v", err)
		return
	}
	home, tmp := filepath.Join(base, "h"), filepath.Join(base, "t")
	for _, d := range []string{home, tmp} {
		if err := os.Mkdir(d, 0o700); err != nil {
			_ = os.RemoveAll(base)
			t.Fatalf("host.Guard: making %s: %v", d, err)
			return
		}
	}
	t.Cleanup(func() {
		left := leftovers([]string{home, tmp})
		if err := os.RemoveAll(base); err != nil {
			t.Errorf("host.Guard: removing %s: %v", base, err)
		}
		for _, l := range left {
			t.Errorf("host.Guard: the test left %s", l)
		}
	})
	if err := setenvChecked(t, envHome, home); err != nil {
		t.Fatalf("host.Guard: %v", err)
		return
	}
	if err := setenvChecked(t, envTmp, tmp); err != nil {
		t.Fatalf("host.Guard: %v", err)
	}
}

// setenvChecked calls t.Setenv and turns its panic in a parallel test into an error.
func setenvChecked(t testing.TB, key, value string) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("cannot guard a parallel test (t.Setenv refused: %v); "+
				"a parallel test is covered by host.Main only", r)
		}
	}()
	t.Setenv(key, value)
	return nil
}
