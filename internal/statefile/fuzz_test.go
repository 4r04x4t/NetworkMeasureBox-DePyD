package statefile

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// FuzzStateRead (brief 6.2): any file content gives either a value or an "absent" reason of
// AbsentReasons, never a panic, and never more than max_bytes read.
func FuzzStateRead(f *testing.F) {
	for _, seed := range []string{`{"format":"nmb-x/1","until":1.5}`, `{"until":1,"until":2}`, "\xff", "",
		`[[[[[[[[[[[[[[[[[[[[[[[[[[[[[[[[[[]]]]]]]]]]]]]]]]]]]]]]]]]]]]]]]]]`, `{"until":9007199254740992}`,
		`{"a":"\ud800"}`, "{} {}", `{"format":"x"}` + "\n"} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, content []byte) {
		fx := newFixture(t)
		if err := os.WriteFile(filepath.Join(fx.path, "f.json"), content, 0o600); err != nil {
			t.Fatal(err)
		}
		r := FileRule{UID: me(), GID: AnyGroup, Mode: 0o600, MaxBytes: 256}
		var v map[string]any
		err := fx.dir.ReadJSON("f.json", r, &v)
		if err == nil {
			if len(content) > 256 {
				t.Fatalf("read %d bytes over the limit", len(content))
			}
			return
		}
		if !slices.Contains(AbsentReasons(), ReasonOf(err)) {
			t.Fatalf("reason %q of %v is not an absent reason", ReasonOf(err), err)
		}
		if v != nil {
			t.Fatal("a refused read changed the value")
		}
	})
}

// FuzzTempName: the hand-written matcher of the sweep agrees with the regular expression of
// brief 3.11.4 for every name (folder entries are input from whoever can write the folder).
func FuzzTempName(f *testing.F) {
	re := regexp.MustCompile(`^\.[a-z0-9_.-]{1,64}\.[0-9]{1,10}\.[0-9a-f]{16}\.tmp$`)
	for _, seed := range []string{".a.1.0123456789abcdef.tmp", "...1.0123456789abcdef.tmp", ".a.12345678901.0123456789abcdef.tmp",
		".a.1.0123456789abcdeF.tmp", ".a..0123456789abcdef.tmp", "a.1.0123456789abcdef.tmp", ".a.b.1.0123456789abcdef.tmp",
		tempName("Box.JSON", 4194304, [tempRandBytes]byte{1, 2, 3}),
		"." + strings.Repeat("a", 64) + ".1.0123456789abcdef.tmp", "." + strings.Repeat("a", 65) + ".1.0123456789abcdef.tmp"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, name string) {
		if got, want := isTempName(name), re.MatchString(name); got != want {
			t.Fatalf("isTempName(%q) = %v, the pattern says %v", name, got, want)
		}
	})
}
