package speedconf

import (
	"os"
	"path/filepath"
	"testing"

	"nmb/internal/config/schema"
	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

// me is the test's own user: it owns the folder and the file.
func me() uint32 { return uint32(os.Getuid()) } // #nosec G115 -- a uid fits uint32

// confDir is a folder of the test user, mode 0755, with nmb.conf holding text (mode 0644).
func confDir(t *testing.T, text string) Source {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "nmb")
	if err := os.Mkdir(dir, 0o755); err != nil { // #nosec G301 -- the settings folder's mode
		t.Fatal(err)
	}
	if text != "" {
		writeConf(t, dir, text, 0o644)
	}
	return Source{Folder: dir, Owner: me()}
}

func writeConf(t *testing.T, dir, text string, mode os.FileMode) {
	t.Helper()
	p := filepath.Join(dir, FileName)
	if err := os.WriteFile(p, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
}

func table(t testing.TB) *schema.Table {
	t.Helper()
	return schema.Load()
}

// hasIssue reports whether the issues hold one with this key and code.
func hasIssue(is []Issue, key, code string) bool {
	for _, i := range is {
		if i.Key == key && i.Code == code {
			return true
		}
	}
	return false
}
