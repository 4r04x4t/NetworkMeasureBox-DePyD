//go:build !router

package general

import (
	"os"
	"path/filepath"
	"testing"

	"nmb/internal/config/speedconf"
)

// S-11h: [telegram] summary_hour of root's nmb.conf: a valid hour is taken, a missing key or
// file is the default, a value out of range is the default and called invalid.
func TestReadSummaryHour(t *testing.T) {
	uid := uint32(os.Getuid()) // #nosec G115 -- a uid fits
	for _, tc := range []struct {
		text   string
		hour   int
		source string
	}{
		{"", DefaultSummaryHour, "default"},
		{"[telegram]\nsummary_hour = 21\n", 21, "file"},
		{"[telegram]\nsummary_hour = 0\n", 0, "file"},
		{"[telegram]\nsummary_hour = 24\n", DefaultSummaryHour, "invalid"},
		{"[telegram]\nsummary_hour = eight\n", DefaultSummaryHour, "invalid"},
		{"[web]\nsummary_hour = 3\n", DefaultSummaryHour, "default"},
	} {
		dir := privateDir(t)
		if tc.text != "" {
			if err := os.WriteFile(filepath.Join(dir, speedconf.FileName), []byte(tc.text), 0o644); err != nil { // #nosec G306 -- root's file is world-readable
				t.Fatal(err)
			}
		}
		h, src := ReadSummaryHour(speedconf.Source{Folder: dir, Owner: uid})
		if h != tc.hour || src != tc.source {
			t.Errorf("%q: %d %s, want %d %s", tc.text, h, src, tc.hour, tc.source)
		}
	}
}
