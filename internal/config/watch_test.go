package config

import (
	"os"
	"path/filepath"
	"testing"

	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/tier"
)

// replaceFile puts text at nmb.conf through a rename (a new inode), as an editor or a root-run
// tool does, with mode.
func replaceFile(t *testing.T, b *bed, text string, mode os.FileMode) {
	t.Helper()
	tmp := filepath.Join(b.confDir, "outside.tmp")
	if err := os.WriteFile(tmp, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(tmp, mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, b.file()); err != nil {
		t.Fatal(err)
	}
}

// TestOutsideReplacementCaught: a replacement keeping the owner is read as outside input and the
// next save writes mode 0640 again; a replacement the store may not read (here a link to a file
// elsewhere, the unprivileged stand-in for a file of another owner) keeps the published values, status unreadable,
// every save refused, event config_unreadable (O-F04-251; brief 3.2).
func TestOutsideReplacementCaught(t *testing.T) {
	b := newPendBed(t)
	b.write("[web]\nport = 8080\n")
	s := b.openWith(false)
	replaceFile(t, b.bed, "[web]\nport = 8090\n", 0o644)
	if s.Reload(); get(t, s, "web.port") != "8090" {
		t.Fatal("outside replacement not published")
	}
	b.waitKind("config_reloaded")
	if _, err := update(s, "api", set("iperf.duration", "20")); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(b.file()); err != nil || fi.Mode().Perm() != 0o640 {
		t.Fatalf("mode after the next save: %v %v", fi.Mode(), err)
	}
	target := filepath.Join(t.TempDir(), "elsewhere.conf")
	if err := os.WriteFile(target, []byte("[web]\nport = 9999\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(b.file()); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, b.file()); err != nil {
		t.Fatal(err)
	}
	s.Reload()
	b.waitKind("config_unreadable")
	if state, reason := s.Snapshot().State(); state != StateUnreadable || reason == "" || get(t, s, "web.port") != "8090" {
		t.Fatalf("state %s (%s), port %s", state, reason, get(t, s, "web.port"))
	}
	if _, err := update(s, "api", set("web.port", "8091")); codeOf(err) != codeNoFile {
		t.Fatalf("save over an unreadable file: %v", err)
	}
}

// TestWatchInPlaceWaitsOnePoll: a write in place (same inode) is published only after it stayed
// unchanged across one more poll, so a file cut while being written is never published
// (O-F04-248, T-32).
func TestWatchInPlaceWaitsOnePoll(t *testing.T) {
	b := newPendBed(t)
	b.write("[web]\nport = 8080\n")
	s := b.openWith(false)
	id := s.Snapshot().ID()
	if s.Reload(); s.Reload().ID() != id {
		t.Fatal("an unchanged file was published again")
	}
	f, err := os.OpenFile(b.file(), os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("[web]\nport = 80"); err != nil {
		t.Fatal(err)
	}
	if s.Reload(); get(t, s, "web.port") != "8080" {
		t.Fatal("a write in place was published at the first poll")
	}
	if _, err := f.WriteString("99\n"); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if s.Reload(); get(t, s, "web.port") != "8080" {
		t.Fatal("a still-changing file was published")
	}
	if s.Reload(); get(t, s, "web.port") != "8099" {
		t.Fatal("an unchanged write in place was not published")
	}
}

// TestWatchTicker: the poll runs on the store's clock every WatchPeriod (brief 5.3).
func TestWatchTicker(t *testing.T) {
	b := newPendBed(t)
	b.write("[web]\nport = 8080\n")
	s := b.openWith(false)
	replaceFile(t, b.bed, "[web]\nport = 8095\n", 0o600)
	b.clock.Advance(WatchPeriod)
	b.waitKind("config_reloaded")
	if get(t, s, "web.port") != "8095" {
		t.Fatal("not reloaded on the tick")
	}
}

// TestOutsideReplacementOwnerRoot: a replacement whose owner is no longer the store's user
// (here uid 1, set by root in a netns bed) keeps the published values, status unreadable with
// reason wrong_owner, every save refused (O-F04-251). It needs root, so it runs in the netns
// tier with the users feature.
func TestOutsideReplacementOwnerRoot(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"), tier.Feature("users"))
	netns.Run(t, func(*netns.Bed) {
		b := newPendBed(t)
		b.write("[web]\nport = 8080\n")
		s := b.openWith(false)
		replaceFile(t, b.bed, "[web]\nport = 9999\n", 0o640)
		if err := os.Lchown(b.file(), 1, 1); err != nil {
			t.Fatal(err)
		}
		s.Reload()
		if state, reason := s.Snapshot().State(); state != StateUnreadable || reason != "wrong_owner" || get(t, s, "web.port") != "8080" {
			t.Fatalf("state %s (%s), port %s", state, reason, get(t, s, "web.port"))
		}
		if _, err := update(s, "api", set("web.port", "8081")); codeOf(err) != codeNoFile {
			t.Fatalf("save over a file of another owner: %v", err)
		}
	}, netns.Users(2))
}
