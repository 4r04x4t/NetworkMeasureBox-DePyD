//go:build !router

package settings

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tbclock "nmb/internal/testbed/clock"
)

// pythonFile is collector.json as the Python server writes it (json.dumps(indent=2)), with a
// member the native server does not know.
const pythonFile = `{
  "admin_password": "pbkdf2$c2FsdA==$a2V5",
  "tokens": {
    "shop-1": {
      "digest": "DIGEST",
      "created": 1700000000
    }
  },
  "future_member": [1, 2]
}`

func pythonSnapshot(t *testing.T, token string) *Snapshot {
	t.Helper()
	s, err := Parse([]byte(strings.Replace(pythonFile, "DIGEST", Digest(token), 1)))
	if err != nil {
		t.Fatalf("Parse(python file) = %v", err)
	}
	return s
}

func TestPythonFileOpensAndKeepsUnknownMembers(t *testing.T) {
	s := pythonSnapshot(t, "nmbc_python")
	tok, ok := s.Lookup("nmbc_python")
	if !ok || tok.Name != "shop-1" || tok.MaxBoxes != 0 {
		t.Fatalf("Lookup = %+v %v, want shop-1 without a box limit", tok, ok)
	}
	out, err := s.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"future_member"`, `"admin_password": "pbkdf2$c2FsdA==$a2V5"`, Digest("nmbc_python")} {
		if !strings.Contains(string(out), want) {
			t.Errorf("rewritten file lost %s:\n%s", want, out)
		}
	}
}

func TestLookupRefusesWhatIsNoToken(t *testing.T) {
	s := pythonSnapshot(t, "nmbc_python")
	for _, b := range []string{"", "nmbc_python ", " nmbc_python", "nmbc_pythoN", strings.Repeat("a", MaxTokenLen+1), "nmbc_pyth\x00on"} {
		if _, ok := s.Lookup(b); ok {
			t.Errorf("Lookup(%q) accepted", b)
		}
	}
}

func TestTokenNamesAreUniqueForEver(t *testing.T) {
	s := pythonSnapshot(t, "x")
	s2, err := s.WithToken("box-a", Digest("a"), 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s2.WithToken("box-a", Digest("b"), 2, 1); !errors.Is(err, ErrExists) {
		t.Errorf("second box-a: %v, want ErrExists", err)
	}
	s3, err := s2.WithRevoked("box-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s3.Lookup("a"); ok {
		t.Error("a revoked token still authenticates")
	}
	if _, err := s3.WithToken("box-a", Digest("c"), 3, 1); !errors.Is(err, ErrExists) {
		t.Errorf("box-a after revoke: %v, want ErrExists", err)
	}
	for _, bad := range []string{"", "a b", "../x", strings.Repeat("n", 65), "ä"} {
		if _, err := s.WithToken(bad, Digest("d"), 1, 1); !errors.Is(err, ErrName) {
			t.Errorf("WithToken(%q) = %v, want ErrName", bad, err)
		}
	}
	if _, err := s.WithToken("ok", Digest("d"), 1, 0); !errors.Is(err, ErrMaxBoxes) {
		t.Errorf("max boxes 0: %v", err)
	}
}

func TestParseRefusesBrokenFiles(t *testing.T) {
	for name, body := range map[string]string{ // #nosec G101 -- test data, no real credential
		"not json":       `{`,
		"array":          `[]`,
		"short digest":   `{"tokens": {"a": {"digest": "abc"}}}`,
		"upper digest":   `{"tokens": {"a": {"digest": "` + strings.ToUpper(Digest("x")) + `"}}}`,
		"tokens list":    `{"tokens": []}`,
		"password type":  `{"admin_password": 5}`,
		"negative boxes": `{"tokens": {"a": {"digest": "` + Digest("x") + `", "max_boxes": -1}}}`,
		"too large":      `{"x": "` + strings.Repeat("a", MaxFileBytes) + `"}`,
	} {
		if _, err := Parse([]byte(body)); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
}

func TestUpdateWritesPrivateFileAtomically(t *testing.T) {
	dir := t.TempDir()
	err := Update(dir, func(s *Snapshot) (*Snapshot, error) { return s.WithToken("a", Digest("k"), 1, 1) })
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(dir, FileName))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode %v (%v), want 0600", fi.Mode().Perm(), err)
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 {
		t.Errorf("folder holds %d entries, want only %s", len(ents), FileName)
	}
	s, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Lookup("k"); !ok {
		t.Error("written token not found")
	}
}

func TestLoadRefusesLink(t *testing.T) {
	dir := t.TempDir()
	if err := os.Symlink("/etc/passwd", filepath.Join(dir, FileName)); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); !errors.Is(err, ErrNotRegular) {
		t.Errorf("Load through a link = %v, want ErrNotRegular", err)
	}
}

func TestHolderSeesChangeAfterCheckInterval(t *testing.T) {
	dir := t.TempDir()
	clk := tbclock.New(time.Unix(1_800_000_000, 0), time.UTC)
	add := func(name, key string) {
		t.Helper()
		if err := Update(dir, func(s *Snapshot) (*Snapshot, error) { return s.WithToken(name, Digest(key), 1, 1) }); err != nil {
			t.Fatal(err)
		}
	}
	add("a", "ka")
	h, err := NewHolder(dir, clk, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := Update(dir, func(s *Snapshot) (*Snapshot, error) { return s.WithRevoked("a") }); err != nil {
		t.Fatal(err)
	}
	clk.Advance(CheckEvery / 2)
	if s, _ := h.Current(); s == nil {
		t.Fatal("no snapshot")
	} else if _, ok := s.Lookup("ka"); !ok {
		t.Error("file read again before CheckEvery")
	}
	clk.Advance(CheckEvery)
	if s, _ := h.Current(); s == nil {
		t.Fatal("no snapshot")
	} else if _, ok := s.Lookup("ka"); ok {
		t.Error("revoked token still valid after CheckEvery")
	}
}

func TestHolderBrokenFileFailsClosedAfterStaleFor(t *testing.T) {
	dir := t.TempDir()
	clk := tbclock.New(time.Unix(1_800_000_000, 0), time.UTC)
	if err := Update(dir, func(s *Snapshot) (*Snapshot, error) { return s.WithToken("a", Digest("ka"), 1, 1) }); err != nil {
		t.Fatal(err)
	}
	var alarms []bool
	h, err := NewHolder(dir, clk, func(b bool) { alarms = append(alarms, b) })
	if err != nil {
		t.Fatal(err)
	}
	good, _ := os.ReadFile(filepath.Join(dir, FileName)) // #nosec G304 -- a test fixture path (the test's temp folder or a repository file)
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	clk.Advance(CheckEvery)
	if _, ok := h.Current(); !ok || !h.Broken() {
		t.Fatalf("at the first failed reload: ok=%v broken=%v, want the old snapshot and the alarm", ok, h.Broken())
	}
	clk.Advance(StaleFor + time.Second)
	if _, ok := h.Current(); ok {
		t.Fatal("a broken file still authenticates after StaleFor")
	}
	if err := os.WriteFile(filepath.Join(dir, FileName), good, 0o600); err != nil { // #nosec G703 -- a path inside the test's temp folder
		t.Fatal(err)
	}
	clk.Advance(CheckEvery)
	if _, ok := h.Current(); !ok || h.Broken() {
		t.Fatal("a good file did not restore service")
	}
	if len(alarms) != 2 || !alarms[0] || alarms[1] {
		t.Errorf("alarms %v, want [true false]", alarms)
	}
}
