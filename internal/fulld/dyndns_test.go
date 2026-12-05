//go:build !router

package fulld

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nmb/internal/testbed/host"
)

// Root's [duckdns] keys are read, the page's file wins key by key, a bad line changes nothing,
// root's file is never written, and Remove takes the page's values away.
func TestDyndnsStore(t *testing.T) {
	p := storedPlaces(t)
	conf, err := host.Layout(t).Dir(host.RootConfig)
	if err != nil {
		t.Fatal(err)
	}
	p.ConfFolder = conf
	root := "[duckdns]\nenabled = true\ndomain = rootbox\ntoken = 00000000-0000-0000-0000-00000000000a\nupdate_interval_min = 30\n"
	rootPath := filepath.Join(conf, "nmb.conf")
	if err := os.WriteFile(rootPath, []byte(root), 0o644); err != nil { // #nosec G306 -- root's file is world-readable
		t.Fatal(err)
	}
	st := dyndnsStore{p}
	s, err := st.Load()
	if err != nil || !s.Enabled || s.Domain != "rootbox" || s.IntervalMin != 30 || !s.Ready() {
		t.Fatalf("root: %+v %v", s, err)
	}
	s.Domain, s.IntervalMin = "pagebox", 5
	if err := st.Save(s); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.Load(); got.Domain != "pagebox" || got.IntervalMin != 5 || got.Token != s.Token {
		t.Fatalf("page: %+v", got)
	}
	file := filepath.Join(p.StateRoot, folderName, dyndnsFile)
	if fi, err := os.Stat(file); err != nil || fi.Mode().Perm() != stateFileMode {
		t.Fatalf("%v %v", fi, err)
	}
	if err := os.WriteFile(file, []byte("domain = Bad Name\nupdate_interval_min = 99999\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.Load(); got.Domain != "rootbox" || got.IntervalMin != 30 {
		t.Fatalf("bad lines: %+v", got)
	}
	if b, _ := os.ReadFile(rootPath); string(b) != root { // #nosec G304 -- the test's own file
		t.Fatal("root's file was written")
	}
	if err := st.Remove(); err != nil || st.Remove() != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) || strings.Contains(root, "pagebox") {
		t.Fatal("the page's file stayed")
	}
}
