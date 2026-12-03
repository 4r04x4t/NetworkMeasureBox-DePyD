//go:build !router

package ookla

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The code's pins are the spec's, and the brief's truncated pins (S-06) are their ends.
func TestPinsMatchSpec(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "spec", "engines", "ookla.json")) // #nosec G304 -- the repository's spec file
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Version string            `json:"version"`
		Pins    map[string]string `json:"pins"`
	}
	if err := json.Unmarshal(raw, &spec); err != nil || spec.Version != PinnedVersion || len(spec.Pins) != len(pins()) {
		t.Fatalf("spec %+v %v", spec, err)
	}
	for a, h := range pins() {
		if spec.Pins[a] != h {
			t.Errorf("%s: code %s spec %s", a, h, spec.Pins[a])
		}
	}
	for a, ends := range map[string][2]string{"x86_64": {"5690596c", "eeb7"}, "aarch64": {"3953d231", "31bd3"}} {
		if h := pins()[a]; !strings.HasPrefix(h, ends[0]) || !strings.HasSuffix(h, ends[1]) {
			t.Errorf("%s: %s is not the brief's pin", a, h)
		}
	}
	if _, _, ok := pinFor("mips"); ok {
		t.Error("a pin for MIPS")
	}
	if u, _, ok := pinFor("arm64"); !ok || !strings.HasSuffix(u, "-linux-aarch64.tgz") {
		t.Errorf("arm64 url %q", u)
	}
}
