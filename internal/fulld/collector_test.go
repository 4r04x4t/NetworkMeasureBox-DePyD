//go:build !router

package fulld

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nmb/internal/collector/client"
	"nmb/internal/identity"
	"nmb/internal/testbed/host"
)

// Root's [collector] keys are read and the page's file wins; the cursor keeps the key and the id
// only; the box id is made once and kept; the scrubber masks the token; Remove takes the page's
// values and the cursor away, never the box id.
func TestCollectorStore(t *testing.T) {
	p := storedPlaces(t)
	conf, err := host.Layout(t).Dir(host.RootConfig)
	if err != nil {
		t.Fatal(err)
	}
	p.ConfFolder = conf
	root := "[system]\nbox_id = Kitchen box\n[collector]\nenabled = true\nurl = https://c.example\ntoken = nmbc_roottoken\ninterval_min = 30\nshare_diagnostics = true\n"
	if err := os.WriteFile(filepath.Join(conf, "nmb.conf"), []byte(root), 0o644); err != nil { // #nosec G306 -- root's file is world-readable
		t.Fatal(err)
	}
	c := collectorStore{p}
	s, err := c.Load()
	if err != nil || !s.Ready() || s.IntervalMin != 30 || !s.ShareDiagnostics || c.boxName() != "Kitchen box" {
		t.Fatalf("root: %+v %v", s, err)
	}
	s.URL = "https://other.example/nmb"
	if err := c.Save(s); err != nil {
		t.Fatal(err)
	}
	if got, _ := c.Load(); got.URL != s.URL || got.Token != "nmbc_roottoken" {
		t.Fatalf("page: %+v", got)
	}
	k := cursors{c}
	if cur, err := k.Load(); err != nil || cur != (client.Cursor{}) {
		t.Fatalf("empty cursor: %+v %v", cur, err)
	}
	if err := k.Save(client.Cursor{Key: s.Key(), SpeedID: 42}); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(p.StateRoot, folderName, cursorFile)) // #nosec G304 -- the test's own file
	if cur, _ := k.Load(); cur.SpeedID != 42 || strings.Contains(string(raw), "roottoken") {
		t.Fatalf("cursor: %+v %q", cur, raw)
	}
	id := c.boxUID()
	if identity.CheckNative(id) != "" || c.boxUID() != id {
		t.Fatalf("box id %q", id)
	}
	if got := c.scrub("error near nmbc_roottoken here"); strings.Contains(got, "roottoken") {
		t.Fatalf("scrub: %q", got)
	}
	if err := c.Remove(); err != nil {
		t.Fatal(err)
	}
	if cur, _ := k.Load(); cur.SpeedID != 0 || c.boxUID() != id {
		t.Fatal("remove")
	}
	if got, _ := c.Load(); got.URL != "https://c.example" {
		t.Fatalf("after remove: %+v", got)
	}
}
