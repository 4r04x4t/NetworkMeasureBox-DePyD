//go:build nmbprobe

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The trace workload: --once runs the daemon through its start and its clean stop, in a state
// in which nmbd itself refuses (the probe skips sandbox.Require by design), and says so in its
// sandbox_state line. A second run finds the clean marker of the first.
func TestOnceRunsStartAndCleanStop(t *testing.T) {
	root := runRoot(t)
	for run, wantStop := range []string{"clean", "clean"} {
		var out, errOut bytes.Buffer
		if code := runProbe(&out, &errOut, root); code != 0 || errOut.Len() != 0 {
			t.Fatalf("run %d: exit %d, stderr %q", run, code, errOut.String())
		}
		text := out.String()
		for _, want := range []string{`"event":"component_start"`, `"event":"sandbox_state"`, `"state":"unsupported"`, `"event":"component_stop"`} {
			if !strings.Contains(text, want) {
				t.Errorf("run %d: no %s in %s", run, want, text)
			}
		}
		data, err := os.ReadFile(filepath.Join(root, folderName, "run.json")) // #nosec G304 -- a file of the test's own folder
		var marker map[string]any
		if err != nil || json.Unmarshal(data, &marker) != nil || marker["stop"] != wantStop {
			t.Fatalf("run %d: run.json %q, %v", run, data, err)
		}
	}
}
