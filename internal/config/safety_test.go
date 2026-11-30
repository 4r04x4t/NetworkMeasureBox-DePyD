package config

import (
	"context"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"nmb/internal/config/ini"
)

func update(s *Store, channel string, changes ...Change) (Result, error) {
	return s.Writer(channel).Update(context.Background(), changes)
}

func set(key, v string) Change { return Change{Key: key, Op: OpSet, Value: v} }

func codesOf(err error) []string {
	var out []string
	if ve, ok := err.(*ValidationError); ok {
		for _, is := range ve.Issues {
			out = append(out, is.Key+"="+is.Code)
		}
	}
	return out
}

// afterEnd is the default DHCP range end moved by n addresses (no address literal in a test).
func afterEnd(b *bed, n int) string {
	k, _ := b.tab.Lookup("network.dhcp_range_end")
	a := netip.MustParseAddr(k.Default).As4()
	a[3] = byte(int(a[3]) + n) // #nosec G115 -- the default end is .200; n stays within a byte
	return netip.AddrFrom4(a).String()
}

// TestCrossKeyRulesRefuseAll: a change set that breaks a refusing rule of rules.json is refused
// as a whole, every broken rule reported, nothing written (F-04a 3.9.3, 3.10.1; brief 3.10.1,
// section 7 "one error refuses all").
func TestCrossKeyRulesRefuseAll(t *testing.T) {
	const start = "[web]\nport = 8080\n"
	b := newBed(t)
	b.write(start)
	s := b.open()
	_, err := update(s, "api",
		set("web.port", "9000"),
		set("network.dhcp_range_start", afterEnd(b, 20)),                            // after the end: R-DHCP
		set("guest_wifi.interface", "wlan1"), set("wifi_uplink.interface", "wlan1")) // one radio: R-RADIO
	got := codesOf(err)
	want := []string{"network.dhcp_range_start=rule:R-DHCP", "guest_wifi.interface=rule:R-RADIO"}
	if !slices.Equal(got, want) {
		t.Fatalf("issues %v, want %v", got, want)
	}
	if b.read() != start || get(t, s, "web.port") != "8080" {
		t.Fatal("a refused change set was written")
	}
	if _, err := update(s, "api", set("network.dhcp_range_start", afterEnd(b, -10))); err != nil {
		t.Fatalf("a change keeping the rule: %v", err)
	}
}

// TestRuleOnlyForChangedKeys: a file that already breaks a rule does not block a save of keys
// the rule does not name; a warn rule (R-ISP) never refuses.
func TestRuleOnlyForChangedKeys(t *testing.T) {
	b := newBed(t)
	b.write("[network]\ndhcp_range_start = " + afterEnd(b, 20) + "\n")
	s := b.open()
	if _, err := update(s, "api", set("web.port", "9000")); err != nil {
		t.Fatalf("unrelated save: %v", err)
	}
	if _, err := update(s, "api", set("isp.contract_down_mbps", "10"), set("isp.guaranteed_down_mbps", "50")); err != nil {
		t.Fatalf("a warn rule refused: %v", err)
	}
	if _, err := update(s, "api", set("network.dhcp_range_end", afterEnd(b, 10))); codesOf(err) == nil {
		t.Fatal("a change of a key of the broken rule was saved")
	}
}

// TestReadBackRefuses: when the written text would not read back as the change set (another
// key's line taken, a removed key still there), the save is refused and nothing is written.
func TestReadBackRefuses(t *testing.T) {
	const start = "[web]\nport = 8080\nhost = 127.0.0.1\n"
	cases := map[string]struct {
		change Change
		text   string
	}{
		"set-not-read-back":  {set("web.port", "9000"), "[web]\nport = 9001\nhost = 127.0.0.1\n"},
		"remove-still-there": {Change{Key: "web.host", Op: OpRemove}, start},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			b := newBed(t)
			b.write(start)
			s := b.open()
			s.applyEdits = func([]byte, []ini.Edit) ([]byte, bool) { return []byte(c.text), false }
			_, err := update(s, "api", c.change)
			if got := codesOf(err); len(got) != 1 || got[0] != c.change.Key+"="+codeSaveFail {
				t.Fatalf("issues %v", got)
			}
			if b.read() != start {
				t.Fatal("written although it did not read back")
			}
		})
	}
}

// TestSaveRefusesTooLarge: a change that makes the file grow past MaxFileBytes is refused with
// file_too_large and the file stays (F-04a 3.4.2, 3.10.4).
func TestSaveRefusesTooLarge(t *testing.T) {
	head := "[web]\nport = 8080\n"
	line := "# " + strings.Repeat("x", 97) + "\n"
	pad := strings.Repeat(line, (MaxFileBytes-len(head))/len(line))
	start := head + pad + strings.Repeat("#", MaxFileBytes-len(head)-len(pad)-1) + "\n"
	if len(start) != MaxFileBytes {
		t.Fatalf("bed file %d bytes", len(start))
	}
	b := newBed(t)
	b.write(start)
	s := b.open()
	if _, err := update(s, "api", set("web.port", "65000")); codeOf(err) != codeTooLarge {
		t.Fatalf("one byte over the limit: %v", err)
	}
	if b.read() != start {
		t.Fatal("the file changed")
	}
	if _, err := update(s, "api", set("web.port", "9000")); err != nil {
		t.Fatalf("at the limit: %v", err)
	}
}

// TestSurroundingWhitespaceRefused: a value with leading or trailing white space is refused
// with its own code, never trimmed into another value.
func TestSurroundingWhitespaceRefused(t *testing.T) {
	b := newBed(t)
	s := b.open()
	for _, v := range []string{" 9000", "9000 ", "9000\t"} {
		if _, err := update(s, "api", set("web.port", v)); codeOf(err) != "whitespace" {
			t.Errorf("%q: %v", v, err)
		}
	}
}

// TestFileModesLiteral: nmb.conf is 0640 and a kept version 0600, as numbers, not as the
// package's own constants (REQ-TS-0016, REQ-TS-0182, T-07).
func TestFileModesLiteral(t *testing.T) {
	b := newBed(t)
	b.write("[web]\nport = 8080\n")
	s := b.open()
	if _, err := update(s, "api", set("web.port", "9000")); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(b.file()); err != nil || st.Mode().Perm() != 0o640 {
		t.Fatalf("nmb.conf mode %v %v", st.Mode(), err)
	}
	vs, err := s.Versions()
	if err != nil || len(vs) != 1 {
		t.Fatal(vs, err)
	}
	if st, err := os.Stat(filepath.Join(b.verDir, vs[0])); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("version mode %v %v", st.Mode(), err)
	}
}

// TestLockSymlinkNotFollowed: a link planted at nmb.conf.lock is never followed: the save is
// refused, the link's target keeps its mode, nmb.conf stays (C01-R06).
func TestLockSymlinkNotFollowed(t *testing.T) {
	const start = "[web]\nport = 8080\n"
	b := newBed(t)
	b.write(start)
	target := filepath.Join(b.confDir, "target")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(b.confDir, LockName)); err != nil {
		t.Fatal(err)
	}
	s := b.open()
	if _, err := update(s, "api", set("web.port", "9000")); codeOf(err) != codeSaveFail {
		t.Fatalf("save through a linked lock: %v", err)
	}
	if st, err := os.Stat(target); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("target mode %v %v", st.Mode(), err)
	}
	if b.read() != start {
		t.Fatal("saved without the real lock")
	}
}

// TestLockHardLinkRefused: a lock file with a second name (a hard link from elsewhere) is
// refused (C01-R06).
func TestLockHardLinkRefused(t *testing.T) {
	b := newBed(t)
	b.write("[web]\nport = 8080\n")
	lock := filepath.Join(b.confDir, LockName)
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(lock, filepath.Join(b.confDir, "other")); err != nil {
		t.Fatal(err)
	}
	s := b.open()
	if _, err := update(s, "api", set("web.port", "9000")); codeOf(err) != codeSaveFail {
		t.Fatalf("save with a hard-linked lock: %v", err)
	}
}

// TestFolderChecks: a folder writable by others, or of another owner, is refused.
func TestFolderChecks(t *testing.T) {
	dir := t.TempDir()
	if f, err := openFolder(dir, me()); err != nil {
		t.Fatalf("own folder: %v", err)
	} else {
		_ = f.close()
	}
	if _, err := openFolder(dir, me()+1); err == nil {
		t.Error("a folder of another owner was taken")
	}
	if err := os.Chmod(dir, 0o777); err != nil { // #nosec G302 -- the hostile folder under test
		t.Fatal(err)
	}
	if _, err := openFolder(dir, me()); err == nil {
		t.Error("a folder writable by others was taken")
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}
	if _, err := openFolder(link, me()); err == nil {
		t.Error("a linked folder was followed")
	}
}
