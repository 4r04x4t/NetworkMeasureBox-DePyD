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
	root := "[system]\nbox_id = Kitchen box\n[collector]\nenabled = true\nurl = https://c.example\ntoken = nmbc_roottoken\ninterval_min = 30\nshare_diagnostics = true\n"
	placeRootConf(t, &p, root)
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
	checkCursorKeepsNoToken(t, p, k, s.Key())
	id := c.boxUID()
	if identity.CheckNative(id) != "" || c.boxUID() != id {
		t.Fatalf("box id %q", id)
	}
	if got := c.scrub("error near nmbc_roottoken here"); strings.Contains(got, "roottoken") {
		t.Fatalf("scrub: %q", got)
	}
	checkRemoveKeepsBoxID(t, c, k, id)
}

// placeRootConf places root's nmb.conf in the bed's config folder and points p at it.
func placeRootConf(t *testing.T, p *Places, root string) string {
	t.Helper()
	conf, err := host.Layout(t).Dir(host.RootConfig)
	if err != nil {
		t.Fatal(err)
	}
	p.ConfFolder = conf
	path := filepath.Join(conf, "nmb.conf")
	if err := os.WriteFile(path, []byte(root), 0o644); err != nil { // #nosec G306 -- root's file is world-readable
		t.Fatal(err)
	}
	return path
}

// checkCursorKeepsNoToken: the cursor starts empty, is kept, and its file holds no token.
func checkCursorKeepsNoToken(t *testing.T, p Places, k cursors, key string) {
	t.Helper()
	if cur, err := k.Load(); err != nil || cur != (client.Cursor{}) {
		t.Fatalf("empty cursor: %+v %v", cur, err)
	}
	if err := k.Save(client.Cursor{Key: key, SpeedID: 42}); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(p.StateRoot, folderName, cursorFile)) // #nosec G304 -- the test's own file
	if cur, _ := k.Load(); cur.SpeedID != 42 || strings.Contains(string(raw), "roottoken") {
		t.Fatalf("cursor: %+v %q", cur, raw)
	}
}

// checkRemoveKeepsBoxID: Remove takes the page's values and the cursor, never the box id.
func checkRemoveKeepsBoxID(t *testing.T, c collectorStore, k cursors, id string) {
	t.Helper()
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
