package config

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestBootCopySyncDebounced: saves within BootCopyDebounce give one boot-copy-sync request; a
// save that leaves the masked text unchanged (a secret) requests nothing (F-04a 3.7 point 4).
func TestBootCopySyncDebounced(t *testing.T) {
	b := newBed(t)
	b.write("[web]\nport = 8080\n\n[network]\npppoe_password = first-s3cret\n")
	calls := make(chan struct{}, 8)
	opts := b.options()
	opts.BootCopySync = func(context.Context) error { calls <- struct{}{}; return nil }
	s, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	for _, p := range []string{"8081", "8082", "8083"} {
		if _, err := update(s, "api", set("web.port", p)); err != nil {
			t.Fatal(err)
		}
	}
	b.clock.Advance(BootCopyDebounce)
	waitSignal(t, calls, "boot-copy-sync request")
	if _, err := update(s, "api", set("network.pppoe_password", "s3cret-example")); err != nil {
		t.Fatal(err)
	}
	if _, err := update(s, "api", set("network.pppoe_password", "other-s3cret")); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	pending := s.syncPending
	s.mu.Unlock()
	if pending {
		t.Fatal("a save that left the masked text as synced requested a sync")
	}
	b.clock.Advance(BootCopyDebounce)
	if _, err := update(s, "api", set("web.port", "8084")); err != nil {
		t.Fatal(err)
	}
	b.clock.Advance(BootCopyDebounce)
	waitSignal(t, calls, "boot-copy-sync request")
	select {
	case <-calls:
		t.Fatal("more requests than masked changes")
	default:
	}
}

// TestBootCopyTakeOverEditedLinesOnly: only the lines the person edited, compared with the copy
// the box last wrote, are taken over, so a newer API change of another key is not set back
// (B17, F-04a 3.8.2); the owner can ask for the take-over outside the start-up step.
func TestBootCopyTakeOverEditedLinesOnly(t *testing.T) {
	b := newBed(t)
	b.write("[smtp]\nport = 2525\n\n[iperf]\nduration = 17\n")
	last := []byte("[smtp]\nport = 587\n[iperf]\nduration = 17\n")
	edited := []byte("[smtp]\nport = 587\n[iperf]\nduration = 30\n")
	opts := b.options()
	opts.BootCopy = func(context.Context) (BootCopyAnswer, error) {
		return BootCopyAnswer{Edited: true, Text: edited, LastWritten: last}, nil
	}
	s, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	res, err := s.TakeOverBootCopy(t.Context())
	if err != nil || get(t, s, "smtp.port") != "2525" || get(t, s, "iperf.duration") != "30" || len(res.Changed) != 1 {
		t.Fatalf("%+v %v: port %s duration %s", res, err, get(t, s, "smtp.port"), get(t, s, "iperf.duration"))
	}
	if string(editedLines(edited, nil)) != string(edited) {
		t.Fatal("without a last copy every line counts")
	}
}

// TestUnreadableKeptAside: Reset over an unreadable file first keeps it as the one version
// "unreadable" (its bytes when it is a regular file; a link is recorded empty, never followed)
// and removes every other version (B19, F-04a 3.4.2, O-F04-008).
func TestUnreadableKeptAside(t *testing.T) {
	b := newPendBed(t)
	b.write("[web]\nport = 8080\n")
	s := b.openWith(false)
	if _, err := update(s, "api", set("web.port", "8081")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(b.file(), filepath.Join(b.confDir, "second")); err != nil {
		t.Fatal(err)
	}
	s.Reload()
	res, err := s.Reset(t.Context(), nil)
	if err != nil || !strings.HasSuffix(res.Version, ".unreadable") {
		t.Fatalf("%+v %v", res, err)
	}
	vs, _ := s.Versions()
	if len(vs) != 1 || vs[0] != res.Version {
		t.Fatalf("versions %v", vs)
	}
	data, err := os.ReadFile(filepath.Join(b.verDir, res.Version))
	if err != nil || string(data) != "[web]\nport = 8081\n" {
		t.Fatalf("kept %q %v", data, err)
	}
	target := filepath.Join(t.TempDir(), "target.conf")
	if err := os.WriteFile(target, []byte("[web]\nport = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(b.file()); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, b.file()); err != nil {
		t.Fatal(err)
	}
	res, err = s.Reset(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(b.verDir, res.Version)); len(data) != 0 {
		t.Fatalf("a link was followed: %q", data)
	}
	kept, _ := os.ReadFile(target) // #nosec G304 -- the test's own temporary file
	if string(kept) != "[web]\nport = 1\n" {
		t.Fatal("the link target changed")
	}
}
