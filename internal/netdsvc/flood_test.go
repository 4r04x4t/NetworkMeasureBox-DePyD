//go:build !router

package netdsvc

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"nmb/internal/config/speedconf"
	"nmb/internal/netd/firewall"
)

// SEC-FLOOD: the page's set is checked, kept and used over nmb.conf; a bad or foreign file is
// not used; the loop is nudged.
func TestFloodSettings(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "flood.json")
	conf := func() speedconf.Flood {
		return speedconf.Flood{Protect: true, SynPerSource: 100, SynTotal: 2000, EchoRate: 10, ConnsPerSrc: 300}
	}
	if got := floodSettings(file, conf); !got.Router || got.SynPerSource != 100 || got.HostFilter {
		t.Fatalf("without a file: %+v", got)
	}
	l := &Loop{Firewall: &firewall.Controller{}, FloodFile: file}
	bad := FloodRequest{Protect: true, SynPerSource: 5, SynTotal: 2000, EchoRate: 10, ConnsPerSource: 300}
	if r := l.FloodSet(context.Background(), bad); r.Applied || r.Code != "invalid" {
		t.Fatalf("out of range taken: %+v", r)
	}
	good := FloodRequest{Protect: false, HostFilter: true, SynPerSource: 50, SynTotal: 500, EchoRate: 5, ConnsPerSource: 40}
	if r := l.FloodSet(context.Background(), good); !r.Applied {
		t.Fatalf("not taken: %+v", r)
	}
	select {
	case <-l.nudges():
	default:
		t.Error("the loop was not nudged")
	}
	checkPageFloodSet(t, file, conf)
	checkBadFloodFiles(t, file, conf)
}

// checkPageFloodSet: the page's set is used over nmb.conf and kept in an owner-only file.
func checkPageFloodSet(t *testing.T, file string, conf func() speedconf.Flood) {
	t.Helper()
	got := floodSettings(file, conf)
	if got.Router || !got.HostFilter || got.SynPerSource != 50 || got.SynTotal != 500 || got.EchoRate != 5 || got.ConnsPerSource != 40 {
		t.Fatalf("the page's set: %+v", got)
	}
	if fi, err := os.Stat(file); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode: %v %v", fi, err)
	}
}

// checkBadFloodFiles: a file with a foreign member, a value out of range or not an object is not
// used.
func checkBadFloodFiles(t *testing.T, file string, conf func() speedconf.Flood) {
	t.Helper()
	for _, body := range []string{`{"flood_protect":true,"extra":1}`, `{"syn_per_source":1}`, `[]`} {
		if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := floodSettings(file, conf); got.SynPerSource != 100 || !got.Router {
			t.Errorf("%s used: %+v", body, got)
		}
	}
}
